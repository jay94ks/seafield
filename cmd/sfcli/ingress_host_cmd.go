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

// `ingress alias` and `ingress cert` set what a host made by hand carries:
// the extra names it answers on and the certificates it picks. An app.yaml's
// host takes them from the file.

// ingressHostFlags are the flags of a command that writes one host.
type ingressHostFlags struct {
	cluster  bool
	id       cli.IDFlag
	revision cli.RevisionFlag
}

func (f *ingressHostFlags) register(fs *flag.FlagSet) {
	fs.BoolVar(&f.cluster, "cluster", false, "in the cluster's tree (system administrators)")
	fs.Var(&f.id, "id", "operation `ID` (default: a new one)")
	fs.Var(&f.revision, "if-revision", "only if the tree of the scope is still at this `revision`")
}

// ingressHostName reads HOST: no path and no port.
func ingressHostName(text string) (string, error) {
	a, err := tree.ParseAddress(text)
	if err != nil {
		return "", cli.Usagef("HOST %q: %v", text, err)
	}
	if a.Path != "" && a.Path != "/" || len(a.Ports) != 0 {
		return "", cli.Usagef("HOST %q: write the host alone (no path, no port)", text)
	}
	return a.Host, nil
}

// hostPoint reads the host's mappable from the scope's tree; a host that
// has none yet carries nothing.
func (g *globals) hostPoint(c *cli.Context, s *session, cluster bool, host string) (string, tree.Point, uint64, error) {
	scope, t, rev, err := g.errorTree(c, s, cluster)
	if err != nil {
		return "", tree.Point{}, 0, err
	}
	return scope, t.Points[tree.PointID(tree.PointHost, tree.Address{Host: host})], rev, nil
}

func (g *globals) sendHostOp(c *cli.Context, s *session, f *ingressHostFlags, host, op string, value any, impact string) error {
	scope, _, rev, err := g.hostPoint(c, s, f.cluster, host)
	if err != nil {
		return err
	}
	expected, err := f.revision.Resolve(func() (uint64, error) { return rev, nil })
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(value)
	return g.sendIngressTree(c, s, f.id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{{Op: op, Address: host, Value: raw}}}, expected, impact)
}

func ingressAliasCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "alias",
		Short: "Set the extra names a host answers on",
		Sub: []*cli.Command{
			ingressAliasEditCommand(g, "add", tree.OpAliasAdd, "Answer on NAME.HOST as on HOST"),
			ingressAliasEditCommand(g, "remove", tree.OpAliasRemove, "Stop answering on NAME.HOST"),
			ingressAliasListCommand(g),
		},
	}
}

func ingressAliasEditCommand(g *globals, verb, op, short string) *cli.Command {
	var f ingressHostFlags
	return &cli.Command{
		Name:  verb,
		Args:  "HOST NAME",
		Short: short,
		Long:  short + ". NAME is one label in front of HOST, such as www.",
		Flags: f.register,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 2 || args[1] == "" {
				return cli.Usagef("%s takes HOST NAME", verb)
			}
			host, err := ingressHostName(args[0])
			if err != nil {
				return err
			}
			return g.sendHostOp(c, s, &f, host, op, tree.AliasValue{Alias: args[1]},
				fmt.Sprintf("%s the alias %s.%s of %s.", strings.ToUpper(verb[:1])+verb[1:], args[1], host, host))
		}),
	}
}

func ingressAliasListCommand(g *globals) *cli.Command {
	var cluster bool
	return &cli.Command{
		Name:  "list",
		Args:  "HOST",
		Short: "Show the extra names of a host",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("list takes one HOST")
			}
			host, err := ingressHostName(args[0])
			if err != nil {
				return err
			}
			_, p, _, err := g.hostPoint(c, s, cluster, host)
			if err != nil {
				return err
			}
			rows := []string{}
			for _, a := range p.Aliases {
				rows = append(rows, a+"."+host)
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"name"}}
				for _, n := range rows {
					t.Add(n)
				}
				return t
			})
		}),
	}
}

// parseCertSelector reads one certificate reference: host=NAME[,ecdsa|rsa],
// id=FINGERPRINT, or issuer=NAME,serial=N (the issuer may hold commas).
func parseCertSelector(text string) (tree.CertSelector, error) {
	bad := cli.Usagef("certificate %q: write host=NAME[,ecdsa|rsa], id=FINGERPRINT or issuer=NAME,serial=N", text)
	key, value, ok := strings.Cut(text, "=")
	if !ok || value == "" {
		return tree.CertSelector{}, bad
	}
	switch key {
	case "host":
		name, family, _ := strings.Cut(value, ",")
		if name == "" || family != "" && family != "ecdsa" && family != "rsa" {
			return tree.CertSelector{}, bad
		}
		return tree.CertSelector{Host: name, Family: family}, nil
	case "id":
		return tree.CertSelector{ID: value}, nil
	case "issuer":
		i := strings.LastIndex(value, ",serial=")
		if i <= 0 || i+len(",serial=") == len(value) {
			return tree.CertSelector{}, bad
		}
		return tree.CertSelector{Issuer: value[:i], Serial: value[i+len(",serial="):]}, nil
	}
	return tree.CertSelector{}, bad
}

func certSelectorText(c tree.CertSelector) string {
	switch {
	case c.ID != "":
		return "id=" + c.ID
	case c.Issuer != "":
		return "issuer=" + c.Issuer + ",serial=" + c.Serial
	case c.Family != "":
		return "host=" + c.Host + "," + c.Family
	}
	return "host=" + c.Host
}

func ingressCertCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "cert",
		Short: "Pick the certificates a host presents",
		Sub: []*cli.Command{
			ingressCertSetCommand(g),
			ingressCertShowCommand(g),
			ingressCertClearCommand(g),
		},
	}
}

func ingressCertSetCommand(g *globals) *cli.Command {
	var f ingressHostFlags
	return &cli.Command{
		Name:  "set",
		Args:  "HOST CERT...",
		Short: "Pin the certificates of a host",
		Long: `Replaces the host's certificate list with the CERT arguments, tried in
the order written: the first valid one that covers the requested name is
presented. CERT is id=FINGERPRINT (the whole one or at least 12 characters),
issuer=NAME,serial=N, or host=NAME[,ecdsa|rsa] (the certificate the store
binds to NAME, followed on renewal).

  sfcli ingress cert set example.com id=3f9c2ab17e40
  sfcli ingress cert set example.com host=example.com,ecdsa host=example.com,rsa`,
		Flags: f.register,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) < 2 {
				return cli.Usagef("set takes HOST and at least one CERT")
			}
			host, err := ingressHostName(args[0])
			if err != nil {
				return err
			}
			var v tree.CertValue
			for _, text := range args[1:] {
				sel, err := parseCertSelector(text)
				if err != nil {
					return err
				}
				v.Certificates = append(v.Certificates, sel)
			}
			return g.sendHostOp(c, s, &f, host, tree.OpCertSet, v, fmt.Sprintf("Set %d certificate reference(s) on %s.", len(v.Certificates), host))
		}),
	}
}

func ingressCertClearCommand(g *globals) *cli.Command {
	var f ingressHostFlags
	return &cli.Command{
		Name:  "clear",
		Args:  "HOST",
		Short: "Remove a host's certificate list",
		Long:  "Removes the host's certificate list; the host then takes the list of the nearest host above it.",
		Flags: f.register,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("clear takes one HOST")
			}
			host, err := ingressHostName(args[0])
			if err != nil {
				return err
			}
			return g.sendHostOp(c, s, &f, host, tree.OpCertSet, tree.CertValue{}, fmt.Sprintf("Remove the certificate list of %s.", host))
		}),
	}
}

func ingressCertShowCommand(g *globals) *cli.Command {
	var cluster bool
	return &cli.Command{
		Name:  "show",
		Args:  "HOST",
		Short: "Show a host's certificate list",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("show takes one HOST")
			}
			host, err := ingressHostName(args[0])
			if err != nil {
				return err
			}
			_, p, _, err := g.hostPoint(c, s, cluster, host)
			if err != nil {
				return err
			}
			rows := []string{}
			for _, sel := range p.Certificates {
				rows = append(rows, certSelectorText(sel))
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"order", "certificate"}}
				for i, r := range rows {
					t.Add(i+1, r)
				}
				return t
			})
		}),
	}
}
