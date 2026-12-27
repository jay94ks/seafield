// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// `ingress error` sets error rules on the mappable at an address. A rule
// lives on the mappable, not on the slot, so it can be set where an app.yaml
// built the slot and a deploy keeps it. The page or target a rule sends to is
// an internal slot of the same host, made and removed by these commands.

// errorPlace is the mappable ADDR names: a host, a port group or a path.
func errorPlace(addr string) (string, tree.Address, error) {
	a, err := tree.ParseAddress(addr)
	if err != nil {
		return "", a, cli.Usagef("ADDR %q: %v", addr, err)
	}
	switch {
	case a.Path != "/" && a.Path != "":
		return tree.PointPath, a, nil
	case len(a.Ports) != 0:
		a.Path = "/"
		return tree.PointPort, a, nil
	}
	return tree.PointHost, tree.Address{Host: a.Host, Path: "/"}, nil
}

func errorPointID(kind string, a tree.Address) string {
	if kind == tree.PointHost {
		a = tree.Address{Host: a.Host}
	}
	return tree.PointID(kind, a)
}

// errorPageName names the internal slot the rule at kind and a sends to.
func errorPageName(kind string, a tree.Address) string {
	sum := sha256.Sum256([]byte(kind + " " + a.String()))
	return "errorpage-" + hex.EncodeToString(sum[:8])
}

func errorPageSlot(kind string, a tree.Address) (tree.Address, string) {
	host := tree.Address{Host: a.Host, Path: "/"}
	return host, tree.SlotID(host, true, errorPageName(kind, a))
}

func ingressErrorCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "error",
		Short: "Answer failed or stopped requests with a page or another service",
		Sub: []*cli.Command{
			ingressErrorSetCommand(g),
			ingressErrorClearCommand(g),
			ingressErrorListCommand(g),
			ingressErrorStoppedCommand(g),
			ingressErrorMinimalCommand(g),
		},
	}
}

// errorTree reads the tree of the scope the flags name.
func (g *globals) errorTree(c *cli.Context, s *session, cluster bool) (string, tree.Tree, uint64, error) {
	scope, err := ingressTreeScope(g, s, cluster)
	if err != nil {
		return "", tree.Tree{}, 0, err
	}
	r, err := g.readIngressTree(c, s, scope)
	if err != nil {
		return "", tree.Tree{}, 0, err
	}
	return scope, r.View.Tree, r.View.Roots[scope], nil
}

func ruleSendsTo(r tree.ErrorRule, to string) bool {
	return r.To == to || slices.ContainsFunc(r.Types, func(t tree.TypeRule) bool { return t.To == to })
}

// removeRuleOps removes the rules at address that drop picks, last first so
// that the indexes stay true.
func removeRuleOps(kind, address string, rules []tree.ErrorRule, drop func(tree.ErrorRule) bool) []tree.Op {
	var ops []tree.Op
	for i := len(rules) - 1; i >= 0; i-- {
		if !drop(rules[i]) {
			continue
		}
		raw, _ := json.Marshal(tree.ErrorValue{Kind: kind, Index: i})
		ops = append(ops, tree.Op{Op: tree.OpErrorRemove, Address: address, Value: raw})
	}
	return ops
}

type errorSetFlags struct {
	match, to, health, network, contentType, bodyFile string
	static                                            int
}

// ops builds the change that sets the rule: the page's slot and the rule
// that sends to it, replacing the rule this command set here before.
func (f errorSetFlags) ops(scope string, t tree.Tree, addr string) ([]tree.Op, string, error) {
	kind, a, err := errorPlace(addr)
	if err != nil {
		return nil, "", err
	}
	if (f.to == "") == (f.static == 0) {
		return nil, "", cli.Usagef("set needs exactly one of --to and --static")
	}
	if f.static == 0 && (f.contentType != "" || f.bodyFile != "") || f.static != 0 && (f.health != "" || f.network != "") {
		return nil, "", cli.Usagef("--content-type and --body-file go with --static; --health and --network with --to")
	}
	var match []string
	for _, m := range strings.Split(f.match, ",") {
		if m = strings.TrimSpace(m); m != "" {
			match = append(match, m)
		}
	}
	if len(match) == 0 {
		return nil, "", cli.Usagef("--match takes failures or statuses, such as disabled,no-target,5xx")
	}
	host, slotID := errorPageSlot(kind, a)
	rules := t.Points[errorPointID(kind, a)].Errors
	ops := removeRuleOps(kind, a.String(), rules, func(r tree.ErrorRule) bool { return ruleSendsTo(r, slotID) })
	to, sends := f.to, ""
	_, had := t.Slots[slotID]
	if f.to != tree.ErrorTargetSeafield {
		page := tree.SlotValue{Internal: true, Name: errorPageName(kind, a)}
		if f.static != 0 {
			if f.static < 100 || f.static > 599 {
				return nil, "", cli.Usagef("--static takes an HTTP status from 100 to 599")
			}
			page.Kind, page.Static = tree.SlotStatic, &tree.Static{Status: f.static, ContentType: f.contentType}
			if f.bodyFile != "" {
				body, err := os.ReadFile(f.bodyFile)
				if err != nil {
					return nil, "", err
				}
				if len(body) > tree.StaticBodyMax {
					return nil, "", cli.Usagef("--body-file is larger than 64KiB")
				}
				page.Static.Body = body
			}
			sends = fmt.Sprintf("a fixed %d reply", f.static)
		} else {
			target, err := parseIngressTarget(f.to, scope)
			if err != nil {
				return nil, "", err
			}
			target.Network, target.Health = f.network, f.health
			page.Kind, page.Entries = tree.SlotBalance, []tree.Entry{{Target: target}}
			sends = ingressTargetText(target)
		}
		raw, _ := json.Marshal(page)
		// A slot keeps its kind, so the page set before is made anew.
		if had {
			ops = append(ops, tree.Op{Op: tree.OpSlotRemove, Slot: slotID})
		}
		ops = append(ops, tree.Op{Op: tree.OpSlotAdd, Address: host.String(), Value: raw})
		to = slotID
	} else {
		sends = "the cluster's error page"
	}
	raw, _ := json.Marshal(tree.ErrorValue{Kind: kind, Rule: tree.ErrorRule{Match: match, To: to}})
	ops = append(ops, tree.Op{Op: tree.OpErrorAdd, Address: a.String(), Value: raw})
	if f.to == tree.ErrorTargetSeafield && had {
		ops = append(ops, tree.Op{Op: tree.OpSlotRemove, Slot: slotID})
	}
	return ops, fmt.Sprintf("Answer %s at %s with %s.", strings.Join(match, ","), a, sends), nil
}

func ingressErrorSetCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		f        errorSetFlags
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "set",
		Args:  "ADDR",
		Short: "Send requests that fail at an address to a page or another service",
		Long: `Sets the error rule of ADDR (a host, host:port or host/path), also
where an app.yaml built the slot; a deploy keeps it. --match lists the
ingress failures and upstream statuses it takes over: disabled, no-target,
upstream-dial, timeout, limit, upstream, 403, 5xx, 500-504. The request is
then answered by --static STATUS (--content-type, --body-file up to 64KiB),
by --to KIND/NAME[/SERVICE][:PORT], or by --to @seafield. Running set again
replaces the rule it set before. A rule nearer the request is tried first.

A maintenance page:
  sfcli ingress error set shop.example.com --match disabled --static 503 --body-file notice.html
  sfcli ingress slot disable shop.example.com/    # on
  sfcli ingress slot enable shop.example.com/     # off`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.StringVar(&f.match, "match", "", "comma-separated `failures or statuses`")
			fs.StringVar(&f.to, "to", "", "the `target` that answers, such as app/shop-notice/notice:8080")
			fs.StringVar(&f.network, "network", "", "the target's `network` (when its service has more than one)")
			fs.StringVar(&f.health, "health", "", "health check `path` of the target")
			fs.IntVar(&f.static, "static", 0, "answer with this HTTP `status`")
			fs.StringVar(&f.contentType, "content-type", "", "Content-Type of the static reply")
			fs.StringVar(&f.bodyFile, "body-file", "", "`file` with the static reply's body")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("set takes one ADDR")
			}
			scope, t, current, err := g.errorTree(c, s, cluster)
			if err != nil {
				return err
			}
			ops, impact, err := f.ops(scope, t, args[0])
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: ops}, expected, impact)
		}),
	}
}

// errorClearOps removes every rule at ADDR and the page set here.
func errorClearOps(t tree.Tree, addr string) ([]tree.Op, tree.Address, error) {
	kind, a, err := errorPlace(addr)
	if err != nil {
		return nil, a, err
	}
	ops := removeRuleOps(kind, a.String(), t.Points[errorPointID(kind, a)].Errors, func(tree.ErrorRule) bool { return true })
	if _, slotID := errorPageSlot(kind, a); t.Slots[slotID].ID != "" {
		ops = append(ops, tree.Op{Op: tree.OpSlotRemove, Slot: slotID})
	}
	return ops, a, nil
}

func ingressErrorClearCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "clear",
		Args:  "ADDR",
		Short: "Remove the error rules of an address",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("clear takes one ADDR")
			}
			scope, t, current, err := g.errorTree(c, s, cluster)
			if err != nil {
				return err
			}
			ops, a, err := errorClearOps(t, args[0])
			if err != nil {
				return err
			}
			if len(ops) == 0 {
				return fmt.Errorf("no error rule at %s", a)
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: ops}, expected, fmt.Sprintf("Remove the error rules of %s.", a))
		}),
	}
}

// errorRuleRows lists the rules of the tree, only those of under's host when
// under is set.
func errorRuleRows(t tree.Tree, under *tree.Address) [][]any {
	target := func(to string) string {
		if to == tree.ErrorTargetSeafield || to == "" {
			return to
		}
		s, ok := t.Slots[to]
		if !ok {
			return to
		}
		switch {
		case s.Static != nil:
			return fmt.Sprintf("static %d", s.Static.Status)
		case len(s.Entries) != 0:
			names := make([]string, len(s.Entries))
			for i, e := range s.Entries {
				names[i] = ingressTargetText(e.Target)
			}
			return strings.Join(names, ",")
		}
		return s.Address.String()
	}
	var rows [][]any
	add := func(a tree.Address, kind string, rules []tree.ErrorRule) {
		if under != nil && a.Host != under.Host {
			return
		}
		for i, r := range rules {
			to := target(r.To)
			for _, b := range r.Types {
				to += " " + b.Media + "=" + target(b.To)
			}
			rows = append(rows, []any{a.String(), kind, i, strings.Join(r.Match, ","), strings.TrimSpace(to)})
		}
	}
	for _, p := range t.Points {
		add(p.Address, p.Kind, p.Errors)
	}
	for _, s := range t.Slots {
		add(s.Address, "slot", s.Errors)
	}
	slices.SortFunc(rows, func(x, y []any) int {
		return strings.Compare(fmt.Sprint(x[0], " ", x[1], " ", x[2]), fmt.Sprint(y[0], " ", y[1], " ", y[2]))
	})
	return rows
}

func ingressErrorListCommand(g *globals) *cli.Command {
	var cluster bool
	return &cli.Command{
		Name:  "list",
		Args:  "[ADDR]",
		Short: "List error rules (ADDR: those of its host)",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "the cluster's tree (system administrators)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) > 1 {
				return cli.Usagef("list takes at most one ADDR")
			}
			var under *tree.Address
			if len(args) == 1 {
				_, a, err := errorPlace(args[0])
				if err != nil {
					return err
				}
				under = &a
			}
			_, t, _, err := g.errorTree(c, s, cluster)
			if err != nil {
				return err
			}
			rows := errorRuleRows(t, under)
			if !cluster {
				rows = append(rows, g.fileErrorRuleRows(c, s, under)...)
			}
			out := make([]map[string]any, len(rows))
			for i, r := range rows {
				out[i] = map[string]any{"address": r[0], "kind": r[1], "index": r[2], "match": r[3], "to": r[4]}
			}
			return cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
				table := cli.Rows{Header: []string{"address", "on", "index", "match", "to"}}
				for _, row := range rows {
					table.Add(row...)
				}
				return table
			})
		}),
	}
}

// fileErrorRuleRows are the `errors` rules the apps' files set, which apply
// after the rules of the tree. A failed read leaves them out with a note.
func (g *globals) fileErrorRuleRows(c *cli.Context, s *session, under *tree.Address) [][]any {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	var inv appInventory
	if err := g.composeJSON(ctx, c, s, &inv, "status"); err != nil {
		fmt.Fprintln(c.Err, "note: could not read the error rules of the apps' files:", err)
		return nil
	}
	return appErrorRuleRows(inv.Apps, under)
}

func appErrorRuleRows(apps []control.AppView, under *tree.Address) [][]any {
	var rows [][]any
	for _, v := range apps {
		for i, r := range v.ErrorRules {
			if a, err := tree.ParseAddress(r.Address); under != nil && (err != nil || a.Host != under.Host) {
				continue
			}
			to := r.To
			if r.Missing {
				to += " (target not there)"
			}
			rows = append(rows, []any{r.Address, "file of app/" + v.App, i, strings.Join(r.Match, ","), to})
		}
	}
	return rows
}

func ingressErrorStoppedCommand(g *globals) *cli.Command {
	var (
		cluster     bool
		voted, hold int
		id          cli.IDFlag
		revision    cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "stopped",
		Args:  "ADDR",
		Short: "Set the status of requests to a disabled or held address",
		Long: `Sets what ADDR answers while a slot under it is disabled (--voted,
default 404) or held by the cluster (--hold, default 503). Without either
option both go back to the defaults.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.IntVar(&voted, "voted", 0, "`status` while disabled")
			fs.IntVar(&hold, "hold", 0, "`status` while held")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("stopped takes one ADDR")
			}
			kind, a, err := errorPlace(args[0])
			if err != nil {
				return err
			}
			value := tree.DisabledValue{Kind: kind}
			if voted != 0 || hold != 0 {
				value.Disabled = &tree.Disabled{Voted: voted, Hold: hold}
			}
			scope, _, current, err := g.errorTree(c, s, cluster)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(value)
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{{Op: tree.OpDisabledSet, Address: a.String(), Value: raw}}}, expected, fmt.Sprintf("Set the status of stopped requests at %s.", a))
		}),
	}
}

func ingressErrorMinimalCommand(g *globals) *cli.Command {
	var (
		cluster, off bool
		id           cli.IDFlag
		revision     cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "minimal",
		Args:  "HOST[:PORT]",
		Short: "Replace an app's 4xx and 5xx bodies with the cluster's error page",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			fs.BoolVar(&off, "off", false, "show the app's own bodies again")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("minimal takes one HOST[:PORT]")
			}
			a, err := tree.ParseAddress(args[0])
			if err != nil {
				return cli.Usagef("HOST %q: %v", args[0], err)
			}
			if a.Path != "/" && a.Path != "" {
				return cli.Usagef("minimal is set on a host or host:port, not a path")
			}
			a.Path = "/"
			scope, _, current, err := g.errorTree(c, s, cluster)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return current, nil })
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(tree.MinimalErrorsValue{On: !off})
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{{Op: tree.OpMinimalErrors, Address: a.String(), Value: raw}}}, expected, fmt.Sprintf("Set minimal error bodies at %s.", a))
		}),
	}
}
