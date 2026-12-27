// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// `ingress maintenance` stands another app, or a fixed page, in for every
// address an app's app.yaml built. The record is on the app, so a deploy
// keeps it and covers the addresses it adds.

func ingressMaintenanceCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "maintenance",
		Short: "Answer all of an app's addresses with a notice app or page",
		Sub: []*cli.Command{
			ingressMaintenanceOnCommand(g),
			ingressMaintenanceOffCommand(g),
			ingressMaintenanceListCommand(g),
		},
	}
}

// maintenanceApp reads the APP argument: app/NAME or NAME.
func maintenanceApp(arg string) (string, error) {
	name := strings.TrimPrefix(arg, "app/")
	if name == "" || strings.Contains(name, "/") {
		return "", cli.Usagef("APP is app/NAME, not %q", arg)
	}
	return name, nil
}

type maintenanceOnFlags struct {
	to, contentType, bodyFile string
	static                    int
}

func (f maintenanceOnFlags) value(scope string) (tree.MaintenanceValue, error) {
	var v tree.MaintenanceValue
	if (f.to == "") == (f.static == 0) {
		return v, cli.Usagef("on needs exactly one of --to and --static")
	}
	if f.static == 0 {
		if f.contentType != "" || f.bodyFile != "" {
			return v, cli.Usagef("--content-type and --body-file go with --static")
		}
		target, err := parseIngressTarget(f.to, scope)
		if err != nil {
			return v, err
		}
		if target.Kind != tree.TargetApp || target.Service == "" || target.Port == 0 {
			return v, cli.Usagef("--to takes app/NAME/SERVICE:PORT")
		}
		v.Target = &target
		return v, nil
	}
	if f.static < 100 || f.static > 599 {
		return v, cli.Usagef("--static takes an HTTP status from 100 to 599")
	}
	v.Static = &tree.Static{Status: f.static, ContentType: f.contentType}
	if f.bodyFile != "" {
		body, err := os.ReadFile(f.bodyFile)
		if err != nil {
			return v, err
		}
		if len(body) > tree.StaticBodyMax {
			return v, cli.Usagef("--body-file is larger than 64KiB")
		}
		v.Static.Body = body
	}
	return v, nil
}

func maintenanceText(m tree.Maintenance) string {
	if m.Static != nil {
		return fmt.Sprintf("static %d", m.Static.Status)
	}
	return ingressTargetText(*m.Target)
}

// handMade lists the slots made by hand that send to app: maintenance does
// not cover them.
func handMade(t tree.Tree, tenant, app string) []string {
	var out []string
	for _, s := range t.Slots {
		if s.Auto == nil && slices.ContainsFunc(s.Entries, func(e tree.Entry) bool {
			return e.Target.Kind == tree.TargetApp && e.Target.Tenant == tenant && e.Target.Name == app
		}) {
			out = append(out, s.Address.String())
		}
	}
	slices.Sort(out)
	return out
}

// hasLine reports whether app.yaml built an address for app.
func hasLine(t tree.Tree, tenant, app string) bool {
	for _, s := range t.Slots {
		if s.Auto != nil && s.Owner.Tenant == tenant && s.Owner.App == app {
			return true
		}
	}
	return false
}

func ingressMaintenanceOnCommand(g *globals) *cli.Command {
	var (
		f        maintenanceOnFlags
		id       cli.IDFlag
		revision cli.RevisionFlag
		force    bool
	)
	return &cli.Command{
		Name:  "on",
		Args:  "APP",
		Short: "Stand a notice app or page in for all of an app's addresses",
		Long: `Every address APP's app.yaml built is answered by --to app/NAME/SERVICE:PORT
(an app of the same tenant with an ingress line on each node that serves APP,
such as one with gateway: none) or by --static STATUS (--content-type, --body-file up to
64KiB). While APP is down in maintenance, its addresses stay its own and
answer with the notice. Requests and SSE/WebSocket connections open on APP are ended within
seconds. A deploy of APP keeps the maintenance; "off" ends it.

  sfcli ingress maintenance on app/shop --to app/shop-notice/notice:8080
  sfcli ingress maintenance off app/shop`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&f.to, "to", "", "the `app` that answers, such as app/shop-notice/notice:8080")
			fs.IntVar(&f.static, "static", 0, "answer with this HTTP `status`")
			fs.StringVar(&f.contentType, "content-type", "", "Content-Type of the static reply")
			fs.StringVar(&f.bodyFile, "body-file", "", "`file` with the static reply's body")
			fs.BoolVar(&force, "force", false, "turn on although the notice app has no healthy backend")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("on takes one APP")
			}
			app, err := maintenanceApp(args[0])
			if err != nil {
				return err
			}
			scope, t, current, err := g.errorTree(c, s, false)
			if err != nil {
				return err
			}
			value, err := f.value(scope)
			if err != nil {
				return err
			}
			if have, ok := t.Maintenance[tree.MaintenanceKey(scope, app)]; ok && reflect.DeepEqual(have.Target, value.Target) && reflect.DeepEqual(have.Static, value.Static) {
				fmt.Fprintf(c.Out, "%s is already in maintenance with %s.\n", app, maintenanceText(have))
				return nil
			}
			if !hasLine(t, scope, app) {
				fmt.Fprintf(c.Err, "warning: %s has no address built by app.yaml now\n", app)
			}
			if value.Target != nil {
				health, err := s.Client.StandInHealth(c.Ctx, s.Target, s.Stored.Session, g.timeout, scope, app, *value.Target)
				if err != nil {
					return err
				}
				if len(health.Nodes) == 0 {
					fmt.Fprintf(c.Err, "warning: %s is down, so %s was not checked\n", app, ingressTargetText(*value.Target))
				}
				if err := checkStandIn(c, health, *value.Target, force); err != nil {
					return err
				}
			}
			for _, address := range handMade(t, scope, app) {
				fmt.Fprintf(c.Err, "warning: %s was made by hand and keeps sending to %s\n", address, app)
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(value)
			op := tree.Op{Op: tree.OpMaintenanceSet, Address: tree.MaintenanceKey(scope, app), Value: raw}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected, fmt.Sprintf("Put %s into maintenance.", app))
		}),
	}
}

func ingressMaintenanceOffCommand(g *globals) *cli.Command {
	var (
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "off",
		Args:  "APP",
		Short: "Take an app out of maintenance",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("off takes one APP")
			}
			app, err := maintenanceApp(args[0])
			if err != nil {
				return err
			}
			scope, t, current, err := g.errorTree(c, s, false)
			if err != nil {
				return err
			}
			if _, ok := t.Maintenance[tree.MaintenanceKey(scope, app)]; !ok {
				fmt.Fprintf(c.Out, "%s is not in maintenance.\n", app)
				return nil
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			op := tree.Op{Op: tree.OpMaintenanceClear, Address: tree.MaintenanceKey(scope, app)}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected, fmt.Sprintf("Take %s out of maintenance.", app))
		}),
	}
}

func ingressMaintenanceListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List the apps in maintenance",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no argument")
			}
			scope, t, _, err := g.errorTree(c, s, false)
			if err != nil {
				return err
			}
			var keys []string
			for key := range t.Maintenance {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			out := []map[string]any{}
			for _, key := range keys {
				m := t.Maintenance[key]
				_, app, _ := strings.Cut(key, "/")
				health := ""
				if m.Target != nil {
					h, err := s.Client.StandInHealth(c.Ctx, s.Target, s.Stored.Session, g.timeout, scope, app, *m.Target)
					if err != nil {
						return err
					}
					health = h.Text()
				}
				out = append(out, map[string]any{"app": app, "answers": maintenanceText(m), "target": health})
			}
			return cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
				table := cli.Rows{Header: []string{"app", "answers", "target"}}
				for _, row := range out {
					table.Add(row["app"], row["answers"], row["target"])
				}
				return table
			})
		}),
	}
}
