// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// egressCommandTree is `sfcli egress`: the outbound-connection allow and
// deny lists of the cluster and of each workspace
// (devel/proposals/app-egress.md). An app may reach what the cluster's,
// its workspace's or its own (app.yaml x-sfc.egress) allow list names, and
// nothing a deny list names. Changes are a revision and the entries to add
// or remove, never the whole list.
func egressCommandTree(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "egress",
		Short: "Show or change where tenant apps may connect out to",
		Sub: []*cli.Command{
			egressShowCommand(g),
			egressListCommand(g, netpolicy.Allow),
			egressListCommand(g, netpolicy.Deny),
		},
	}
}

// egressScopeFlags is --cluster (the default) or --cluster-app NAME; the
// tenant is the global --tenant T. Only an explicit --tenant picks a
// tenant's lists: the context's tenant does not, so a plain command reads
// the cluster's.
type egressScopeFlags struct {
	g          *globals
	cluster    bool
	clusterApp string
}

func (f *egressScopeFlags) add(fs *flag.FlagSet) {
	fs.BoolVar(&f.cluster, "cluster", false, "the cluster's lists (the default; --tenant T picks a tenant's)")
	fs.StringVar(&f.clusterApp, "cluster-app", "", "the own allow list of cluster app `NAME` (web or sfc-web); empty, every public address stays open")
}

func (f *egressScopeFlags) scope() (netpolicy.Scope, error) {
	tenant := f.g.tenant
	if f.cluster && tenant != "" {
		return netpolicy.Scope{}, cli.Usagef("--tenant and --cluster do not go together")
	}
	if f.clusterApp != "" {
		if f.cluster || tenant != "" {
			return netpolicy.Scope{}, cli.Usagef("--cluster-app goes without --tenant and --cluster")
		}
		// sfc-web is the image people know; the cluster app is "web".
		name := strings.TrimPrefix(f.clusterApp, "sfc-")
		if !cliprofile.ValidKeyName(name) {
			return netpolicy.Scope{}, cli.Usagef("--cluster-app %q is not a valid name", f.clusterApp)
		}
		return netpolicy.Scope{App: name}, nil
	}
	if tenant != "" && !cliprofile.ValidKeyName(tenant) {
		return netpolicy.Scope{}, cli.Usagef("--tenant %q is not a valid tenant name", tenant)
	}
	return netpolicy.Scope{Tenant: tenant}, nil
}

// egressLevel is the grammar level of the list scope names.
func egressLevel(scope netpolicy.Scope) netpolicy.Level {
	switch {
	case scope.App != "":
		return netpolicy.App
	case scope.Tenant != "":
		return netpolicy.Tenant
	}
	return netpolicy.Cluster
}

func egressNow(c *cli.Context, g *globals, s *session, scope netpolicy.Scope) (control.EgressView, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.Egress(ctx, s.Target, s.Stored.Session, control.EgressQuery{Scope: scope})
}

func egressScopeText(scope netpolicy.Scope) string {
	if scope.Tenant == "" && scope.App != "" {
		return "cluster app " + scope.App
	}
	if scope.Tenant == "" {
		return "cluster"
	}
	if scope.App != "" {
		return "app " + scope.Tenant + "/" + scope.App
	}
	return "tenant " + scope.Tenant
}

func egressShowCommand(g *globals) *cli.Command {
	f := egressScopeFlags{g: g}
	var app string
	return &cli.Command{
		Name:  "show",
		Short: "Show the lists of the cluster, a tenant or an app, and what they let out together",
		Flags: func(fs *flag.FlagSet) {
			f.add(fs)
			fs.StringVar(&app, "app", "", "the app `A` of --tenant: its app.yaml x-sfc.egress list with the lists above it")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("show takes no arguments")
			}
			scope, err := f.scope()
			if err != nil {
				return err
			}
			if app != "" && scope.Tenant == "" {
				return cli.Usagef("--app needs --tenant")
			}
			if app != "" {
				scope.App = app
			}
			v, err := egressNow(c, g, s, scope)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				rows := cli.Rows{Header: []string{"list", "entry", "from", "note"}}
				for _, e := range v.Own.Allow {
					rows.Add("allow", e, egressScopeText(scope), "")
				}
				for _, e := range v.Own.Deny {
					rows.Add("deny", e, egressScopeText(scope), "")
				}
				for _, e := range v.Inherited.Allow {
					rows.Add("allow", e.Entry.String(), e.From.Level.String(), "inherited")
				}
				for _, e := range v.Inherited.Deny {
					rows.Add("deny", e.Entry.String(), e.From.Level.String(), "inherited")
				}
				for _, r := range v.Removed {
					rows.Add("removed", r.Entry.String(), r.From.Level.String(), "denied by "+r.DeniedBy.Level.String()+" ("+r.Deny.String()+")")
				}
				note := fmt.Sprintf("revision %d", v.Revision)
				if v.Automatic {
					note += ", automatic: every public address"
				}
				if scope.App != "" && scope.Tenant != "" {
					note = "from app.yaml x-sfc.egress, changed by a deploy"
				} else if !v.Editable {
					note += ", read only for you"
				}
				rows.Add("-", "-", egressScopeText(scope), note)
				return rows
			})
		}),
	}
}

func egressListCommand(g *globals, list netpolicy.List) *cli.Command {
	short := "Add or remove entries a tenant app may connect to"
	if list == netpolicy.Deny {
		short = "Add or remove entries no app below may connect to (a deny wins over every allow)"
	}
	return &cli.Command{
		Name:  list.String(),
		Short: short,
		Sub:   []*cli.Command{egressEditCommand(g, list, true), egressEditCommand(g, list, false)},
	}
}

func egressEditCommand(g *globals, list netpolicy.List, add bool) *cli.Command {
	var id cli.IDFlag
	f := egressScopeFlags{g: g}
	verb := "remove"
	if add {
		verb = "add"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "ENTRY... [--tenant T | --cluster | --cluster-app NAME]",
		Short: "An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			f.add(fs)
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) == 0 {
				return cli.Usagef("%s %s needs entries, such as: sfcli egress %s %s api.example.com --tenant shop", list, verb, list, verb)
			}
			scope, err := f.scope()
			if err != nil {
				return err
			}
			level := egressLevel(scope)
			if add {
				for _, a := range args {
					if _, err := netpolicy.Egress.Parse(level, list, a); err != nil {
						return err
					}
				}
			}
			v, err := egressNow(c, g, s, scope)
			if err != nil {
				return err
			}
			d := &netpolicy.ListDelta{}
			if add {
				d.Add = args
			} else {
				d.Remove = args
			}
			ch := control.EgressChange{Scope: scope}
			if list == netpolicy.Allow {
				ch.Allow = d
			} else {
				ch.Deny = d
			}
			opID := id.Get()
			summary := fmt.Sprintf("egress %s %s %s (%s)", list, verb, strings.Join(args, " "), egressScopeText(scope))
			if _, err := g.send(c, s, change{Summary: summary, ID: opID, Action: control.EgressAction, Expected: v.Revision, Payload: ch}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "%s egress %s list changed (%s)\n", egressScopeText(scope), list, opID)
			return nil
		}),
	}
}
