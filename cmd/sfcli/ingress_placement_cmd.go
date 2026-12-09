// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// `ingress placement` sets where a mappable is served (tree
// placement-set): which ingress nodes and gateways answer for it. The
// backends stay where they are.

func ingressPlacementCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "placement",
		Short: "Choose the ingress nodes and gateways that serve a host or path",
		Sub: []*cli.Command{
			ingressPlacementSetCommand(g, true),
			ingressPlacementSetCommand(g, false),
		},
	}
}

// placementKind is the mappable ADDR names: a host, a host:port group, or a
// path under one.
func placementKind(a tree.Address) string {
	switch {
	case a.Path != "/":
		return tree.PointPath
	case len(a.Ports) != 0:
		return tree.PointPort
	}
	return tree.PointHost
}

// parsePlaces reads NODE[:GATEWAY] or :GATEWAY, comma-separated.
func parsePlaces(text string) ([]tree.Place, error) {
	var out []tree.Place
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		node, gateway, _ := strings.Cut(part, ":")
		if gateway != "" && gateway != "external" && gateway != "local" {
			return nil, cli.Usagef("--on %q: the gateway is external or local", part)
		}
		out = append(out, tree.Place{Node: node, Gateway: gateway})
	}
	if len(out) == 0 {
		return nil, cli.Usagef("--on needs NODE[:GATEWAY] or :GATEWAY")
	}
	return out, nil
}

func ingressPlacementSetCommand(g *globals, set bool) *cli.Command {
	var (
		cluster  bool
		on       string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	name, short, long := "set", "Serve ADDR only on these ingress nodes and gateways", `Serves ADDR (a host, HOST:PORT, or a path) only on the places --on
names: NODE:GATEWAY (vps1:external), NODE (both gateways of that node) or
:GATEWAY (that gateway on every node). Other ingress nodes do not answer
for it, and its TLS keys go only to these nodes. The backends stay where
they are. System administrators only.`
	if !set {
		name, short, long = "clear", "Serve ADDR wherever its parent is served", `Clears the placement of ADDR: it is served wherever the mappable above it
is (every ingress node when none above is placed).`
	}
	return &cli.Command{
		Name:  name,
		Args:  "ADDR",
		Short: short,
		Long:  long,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree")
			if set {
				fs.StringVar(&on, "on", "", "comma-separated `places`: NODE:GATEWAY, NODE or :GATEWAY")
			}
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("%s takes one ADDR", name)
			}
			a, err := tree.ParseAddress(args[0])
			if err != nil {
				return cli.Usagef("ADDR %q: %v", args[0], err)
			}
			if a.Path == "" {
				a.Path = "/"
			}
			var places []tree.Place
			if set {
				if places, err = parsePlaces(on); err != nil {
					return err
				}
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
			raw, _ := json.Marshal(tree.PlacementValue{Kind: placementKind(a), Placement: places})
			op := tree.Op{Op: tree.OpPlacementSet, Address: a.String(), Value: raw}
			impact := fmt.Sprintf("Serve %s wherever its parent is served.", a)
			if set {
				impact = fmt.Sprintf("Serve %s only on %s.", a, on)
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected, impact)
		}),
	}
}
