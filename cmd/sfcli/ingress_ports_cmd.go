// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/registryroute"
)

// `ingress port` sets a host's port group (tree port-add / port-remove):
// which ports it answers on and whether each is secured (TLS). `ingress
// registry` places a registry (the registry/forward Routable) at its
// authority's host and port, securing that port in the same change
// (docs/reference/registry-actions.md, "ingress 자리").

func ingressPortCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "port",
		Short: "Set the ports a host answers on and whether they are secured",
		Sub: []*cli.Command{
			ingressPortSetCommand(g),
			ingressPortRemoveCommand(g),
		},
	}
}

// ingressPortAddr reads HOST[:PORT[,PORT]] (no path): the port group to
// write and the ports named. Ports of the default group (:80, :443, or a
// bare HOST for both) write the default group, so its plain port can get
// Upgrade and its secured port keep TLS; other ports are their own group.
func ingressPortAddr(text string) (group tree.Address, named []uint16, err error) {
	a, err := tree.ParseAddress(text)
	if err != nil {
		return tree.Address{}, nil, cli.Usagef("ADDR %q: %v", text, err)
	}
	if a.Path != "" && a.Path != "/" {
		return tree.Address{}, nil, cli.Usagef("ADDR %q: write HOST[:PORT[,PORT]] (no path)", text)
	}
	a.Path = "/"
	named = a.Ports
	if len(named) == 0 {
		named = tree.DefaultPorts
	}
	if !slices.ContainsFunc(named, func(n uint16) bool { return !slices.Contains(tree.DefaultPorts, n) }) {
		a.Ports = nil
	}
	return a, named, nil
}

// groupPorts is the port list of group with the named ports' settings
// changed by set: every port the group has keeps what it had.
func groupPorts(t tree.Tree, group tree.Address, named []uint16, set func(*tree.Port)) []tree.Port {
	var written []tree.Port
	if pt, ok := t.Points[tree.PointID(tree.PointPort, group)]; ok {
		written = pt.Ports
	}
	all := groupList(group)
	out := make([]tree.Port, 0, len(all))
	for _, n := range all {
		p := tree.Port{Number: n, Secured: len(group.Ports) == 0 && n == 443}
		if i := slices.IndexFunc(written, func(q tree.Port) bool { return q.Number == n }); i >= 0 {
			p = written[i]
		}
		if slices.Contains(named, n) {
			set(&p)
		}
		out = append(out, p)
	}
	return out
}

func ingressPortSetCommand(g *globals) *cli.Command {
	var (
		cluster, secured, upgrade, noUpgrade bool
		protocols                            string
		id                                   cli.IDFlag
		revision                             cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "set",
		Args:  "HOST[:PORT[,PORT]]",
		Short: "Set a host's port group (secured, protocols, upgrade)",
		Long: `Sets the ports PORT of HOST in the tree (tree port-add). Only the flags
given change; the other ports of the group keep their settings. --secured
(or --secured=false) answers with TLS from the cluster's certificates (a
gateway needs a TLS listener on the port), --protocols limits them
(http/1.1, h2, h3), and --upgrade sends a plain port to the secured one.
The default group of a host is :80 + :443 (secured): HOST:80, HOST:443,
HOST:80,443 and a bare HOST all write it, so 'port set HOST:80 --upgrade'
turns on the HTTP to HTTPS redirect. Other ports are a group of their
own. A registry at host:5443 needs that port secured; 'sfcli ingress
registry set' does it in the same change.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.BoolVar(&secured, "secured", false, "answer with TLS")
			fs.StringVar(&protocols, "protocols", "", "comma-separated `list` of http/1.1, h2 and h3 (default: all)")
			fs.BoolVar(&upgrade, "upgrade", false, "redirect a plain port to the secured port")
			fs.BoolVar(&noUpgrade, "no-upgrade", false, "never redirect a plain port")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("set takes one HOST[:PORT[,PORT]]")
			}
			if upgrade && noUpgrade {
				return cli.Usagef("--upgrade and --no-upgrade cannot be used together")
			}
			a, named, err := ingressPortAddr(args[0])
			if err != nil {
				return err
			}
			var protos []string
			if protocols != "" {
				for _, p := range strings.Split(protocols, ",") {
					p = strings.TrimSpace(p)
					if p != tree.ProtoHTTP1 && p != tree.ProtoHTTP2 && p != tree.ProtoHTTP3 {
						return cli.Usagef("--protocols takes http/1.1, h2 and h3")
					}
					protos = append(protos, p)
				}
			}
			var up *bool
			if upgrade || noUpgrade {
				up = &upgrade
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			// Only the flags given change; a port keeps the rest.
			ports := groupPorts(r.View.Tree, a, named, func(p *tree.Port) {
				if c.Set("secured") {
					p.Secured = secured
				}
				if c.Set("protocols") {
					p.Protocols = protos
				}
				if up != nil {
					p.Upgrade = up
				}
			})
			raw, _ := json.Marshal(tree.PortValue{Ports: ports})
			op := tree.Op{Op: tree.OpPortAdd, Address: a.String(), Value: raw}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected,
				fmt.Sprintf("Set %s ports %s: %s.", a.Host, portList(named), portSummary(ports)))
		}),
	}
}

func ingressPortRemoveCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "remove",
		Args:  "HOST[:PORT[,PORT]]",
		Short: "Remove a host's port group (and what is set on it)",
		Long: `Removes the port group HOST:PORT[,PORT] from the tree (tree port-remove):
its port settings, and the Routable, placement and error settings of that
host:port mappable. Slots under it stay where they are.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("remove takes one HOST[:PORT[,PORT]]")
			}
			a, _, err := ingressPortAddr(args[0])
			if err != nil {
				return err
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			op := tree.Op{Op: tree.OpPortRemove, Address: a.String()}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected,
				fmt.Sprintf("Remove the port group %s of %s.", portList(groupList(a)), a.Host))
		}),
	}
}

func groupList(a tree.Address) []uint16 {
	if len(a.Ports) == 0 {
		return tree.DefaultPorts
	}
	return a.Ports
}

// portSummary is each port's settings in one line.
func portSummary(ports []tree.Port) string {
	parts := make([]string, len(ports))
	for i, p := range ports {
		v := strconv.Itoa(int(p.Number)) + " plain"
		if p.Secured {
			v = strconv.Itoa(int(p.Number)) + " secured"
		}
		if p.Upgrade != nil && *p.Upgrade {
			v += " upgrade"
		}
		if p.Protocols != nil {
			v += " " + strings.Join(p.Protocols, ",")
		}
		parts[i] = v
	}
	return strings.Join(parts, ", ")
}

func portList(ports []uint16) string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = strconv.Itoa(int(p))
	}
	return ":" + strings.Join(out, ",")
}

func ingressRegistryCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "registry",
		Short: "Place a registry in the ingress tree (docker login, push, pull)",
		Sub: []*cli.Command{
			ingressRegistrySetCommand(g),
			ingressRegistryClearCommand(g),
		},
	}
}

// registryPlace is the mappable a registry sits on: the host for :443,
// else the host:port mappable (the registry check wants the whole path).
func registryPlace(text string) (tree.Address, string, uint16, error) {
	a, err := tree.ParseAddress(text)
	if err != nil {
		return tree.Address{}, "", 0, cli.Usagef("ADDR %q: %v", text, err)
	}
	if a.Path != "" && a.Path != "/" || len(a.Ports) > 1 {
		return tree.Address{}, "", 0, cli.Usagef("ADDR %q: write HOST or HOST:PORT, the registry's authority (no path)", text)
	}
	if len(a.Ports) == 0 || a.Ports[0] == 443 {
		return tree.Address{Host: a.Host}, tree.PointHost, 443, nil
	}
	a.Path = "/"
	return a, tree.PointPort, a.Ports[0], nil
}

func ingressRegistrySetCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		registry string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "set",
		Args:  "HOST[:PORT]",
		Short: "Send HOST[:PORT] to a registry",
		Long: `Places the registry (--registry ID) at HOST[:PORT], its authority: the
whole path of that host and port goes to the registry/forward Routable,
which ends TLS with the cluster's certificate and forwards to the
registry's owner node. A port other than 443 is set secured in the same
change. The registry is the tenant's (--tenant), or the cluster's built-in
one with --cluster.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "the cluster's built-in registry, in the cluster's tree (system administrators)")
			fs.StringVar(&registry, "registry", "", "registry `ID`")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || registry == "" {
				return cli.Usagef("set takes one HOST[:PORT] and --registry ID")
			}
			at, kind, port, err := registryPlace(args[0])
			if err != nil {
				return err
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			config := registryroute.Config{Registry: registry}
			if scope != control.IngressClusterScope {
				config.Tenant = scope
			}
			rawConfig, _ := json.Marshal(config)
			var ops []tree.Op
			if kind == tree.PointPort && !r.View.Tree.PortSettings(at, port).Secured {
				raw, _ := json.Marshal(tree.PortValue{Ports: []tree.Port{{Number: port, Secured: true}}})
				ops = append(ops, tree.Op{Op: tree.OpPortAdd, Address: at.String(), Value: raw})
			}
			raw, _ := json.Marshal(tree.RoutableValue{Kind: kind, Routable: &tree.RoutableRef{Kind: registryroute.Kind.Family(), Config: rawConfig}})
			ops = append(ops, tree.Op{Op: tree.OpRoutableSet, Address: at.String(), Value: raw})
			v := control.IngressTreeChange{Scope: scope, Ops: ops}
			if err := g.resolveRoutables(c, s, &v); err != nil {
				return err
			}
			impact := fmt.Sprintf("Send %s:%d to registry %s.", at.Host, port, registry)
			if len(ops) == 2 {
				impact += fmt.Sprintf(" Port %d becomes secured.", port)
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, v, expected, impact)
		}),
	}
}

func ingressRegistryClearCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "clear",
		Args:  "HOST[:PORT]",
		Short: "Stop sending HOST[:PORT] to a registry",
		Long:  `Clears the registry Routable at HOST[:PORT]; the port settings stay.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("clear takes one HOST[:PORT]")
			}
			at, kind, port, err := registryPlace(args[0])
			if err != nil {
				return err
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(tree.RoutableValue{Kind: kind})
			op := tree.Op{Op: tree.OpRoutableSet, Address: at.String(), Value: raw}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected,
				fmt.Sprintf("Stop sending %s:%d to a registry.", at.Host, port))
		}),
	}
}

// resolveRoutables fills each routable-set's Resolved with the latest tag
// every node of the cluster has (server-version ClusterFeatures), as the
// web does before it signs.
func (g *globals) resolveRoutables(c *cli.Context, s *session, v *control.IngressTreeChange) error {
	features, err := g.clusterFeatures(c, s)
	if err != nil {
		return err
	}
	return control.ResolveIngressRoutables(v, features)
}

// clusterFeatures is the X10 feature set every member announces, as the
// server last saw it.
func (g *globals) clusterFeatures(c *cli.Context, s *session) (buildinfo.Features, error) {
	ctx, cancel := g.Deadline(c)
	version, err := s.Client.ServerVersion(ctx, s.Target)
	cancel()
	if err != nil {
		return buildinfo.Features{}, err
	}
	var list []buildinfo.Feature
	for _, name := range version.ClusterFeatures {
		if f, ok := buildinfo.ParseFeature(name); ok && !slices.Contains(list, f) {
			list = append(list, f)
		}
	}
	features, _ := buildinfo.NewFeatures(list...)
	return features, nil
}
