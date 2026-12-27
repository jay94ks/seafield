// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The ingress tree commands (devel/design/ingress-mappable-slots.md, sfcli
// section): `ingress tree` reads one scope's mappables and slots, `ingress
// slot` changes slots by address (ADDR is `host[:port,port][/path]`, the
// form tree.ParseAddress reads) or by --slot ID. Every change is planned
// first (ingress-tree-plan) so a refusal shows its INGRESS_* code, then
// signed as a delta at the scope's revision (ingress-tree-change) or, for
// enable, disable and switch, at the slot's revision (ingress-slot-control).
// Auto slots (built from app.yaml) only take enable, disable and switch.

// ingressTreeScope is --cluster or the tenant ("-" is the cluster).
func ingressTreeScope(g *globals, s *session, cluster bool) (string, error) {
	if cluster {
		if g.tenant != "" {
			return "", cli.Usagef("--cluster and --tenant cannot be used together")
		}
		return control.IngressClusterScope, nil
	}
	return g.Tenant(s, true)
}

func (g *globals) readIngressTree(c *cli.Context, s *session, scope string) (api.IngressTreeReply, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.IngressTree(ctx, s.Target, s.Stored.Session, scope)
}

func ingressTreeCommand(g *globals) *cli.Command {
	var cluster, unpermitted bool
	return &cli.Command{
		Name:  "tree",
		Args:  "[ADDR]",
		Short: "Show the ingress tree: domains, hosts, paths and their slots",
		Long: `Shows the tenant's ingress tree (--cluster: the cluster's, system
administrators). Each slot line has its address, kind, state, who built it
(auto: an app.yaml) and its entries; ADDR shows only that address and
what is under it. --unpermitted lists only the slots that lost their
domain permit (the cluster stops serving them): address, owner and why.
Reading it changes nothing, so it can be run before an upgrade that starts
enforcing the permit to see which slots would stop. The server judges it
with the whole tree; from a server that does not say, only --cluster can be
listed (a tenant's own tree leaves out the points of other owners).`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "the cluster's tree (system administrators)")
			fs.BoolVar(&unpermitted, "unpermitted", false, "only the slots without a domain permit, with the reason (read-only)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) > 1 {
				return cli.Usagef("tree takes at most one ADDR")
			}
			var under *tree.Address
			if len(args) == 1 {
				a, err := tree.ParseAddress(args[0])
				if err != nil {
					return cli.Usagef("ADDR %q: %v", args[0], err)
				}
				under = &a
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			permits, judged := ingressPermitsOf(r.View, scope)
			if unpermitted {
				if !judged {
					return cli.Usagef("this server cannot tell a tenant's slots without a permit; use --cluster")
				}
				return ingressUnpermitted(c, g, scope, r.View.Tree, permits, under)
			}
			rows := ingressTreeRows(r.View.Tree, permits, under)
			out := map[string]any{"scope": scope, "revision": r.View.Revision, "scopeRevision": r.View.Roots[scope], "points": r.View.Tree.Points, "slots": r.View.Tree.Slots, "autoStatus": r.View.AutoStatus}
			err = cli.Print(c.Out, g.output.Format(), out, func() cli.Rows {
				t := cli.Rows{Header: []string{"address", "kind", "state", "owner", "entries", "id", "revision"}}
				for _, row := range rows {
					t.Add(row...)
				}
				return t
			})
			if err == nil && g.output.Format() == cli.Table {
				ingressAutoStatusNotes(c, r.View.AutoStatus)
			}
			return err
		}),
	}
}

// ingressPermitsOf is the slots of the view that lost their domain permit,
// with the reasons. The server judges it with the whole tree (a tenant's own
// tree leaves out the points of other owners); a server that does not say
// leaves it to the cluster view, which holds every point, and judged is false
// for a tenant's view then (the shown states are best effort).
func ingressPermitsOf(v control.IngressTreeView, scope string) (permits map[string]string, judged bool) {
	if v.PermitChecked {
		return v.Unpermitted, true
	}
	return tree.Build(v.Tree).Unpermitted(), scope == control.IngressClusterScope
}

// ingressUnpermitted prints the slots of t that have no domain permit, each
// with its owner and the reason, in address order.
func ingressUnpermitted(c *cli.Context, g *globals, scope string, t tree.Tree, permits map[string]string, under *tree.Address) error {
	type row struct {
		Address string `json:"address"`
		Owner   string `json:"owner"`
		Reason  string `json:"reason"`
		ID      string `json:"id"`
	}
	var rows []row
	for id, why := range permits {
		sl, ok := t.Slots[id]
		if !ok || !ingressUnder(sl.Address, under) {
			continue
		}
		rows = append(rows, row{ingressSlotLabel(sl), ingressOwner(sl.Owner, sl.Auto), why, id})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Address < rows[j].Address || rows[i].Address == rows[j].Address && rows[i].ID < rows[j].ID
	})
	return cli.Print(c.Out, g.output.Format(), map[string]any{"scope": scope, "unpermitted": rows}, func() cli.Rows {
		t := cli.Rows{Header: []string{"address", "owner", "reason"}}
		for _, r := range rows {
			t.Add(r.Address, r.Owner, r.Reason)
		}
		return t
	})
}

// ingressTreeRows walks the built tree depth first, indenting each line by
// its depth; folded (implicit) mappables print no line of their own.
func ingressTreeRows(t tree.Tree, permits map[string]string, under *tree.Address) [][]any {
	v := tree.Build(t)
	var rows [][]any
	seen := map[string]bool{}
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if seen[id] {
			return
		}
		seen[id] = true
		if s, ok := t.Slots[id]; ok {
			if ingressUnder(s.Address, under) {
				rows = append(rows, []any{strings.Repeat("  ", depth) + ingressSlotLabel(s), s.Kind, ingressSlotState(v, permits, s), ingressOwner(s.Owner, s.Auto), ingressEntries(s), s.ID, s.Revision})
			}
			return
		}
		n, ok := v.Nodes[id]
		if !ok {
			return
		}
		next := depth
		if !n.Implicit {
			if ingressUnder(n.Address, under) || under != nil && ingressCovers(n.Address, *under) {
				rows = append(rows, []any{strings.Repeat("  ", depth) + ingressNodeLabel(n) + ingressPlacement(n.Point), "mappable " + n.Kind, ingressPointState(n.Point), ingressPointOwner(n.Point), "-", n.ID, ingressPointRevision(n.Point)})
			}
			next++
		}
		for _, k := range sortedKeys(n.Ports) {
			walk(n.Ports[k], next)
		}
		if n.Path != "" {
			walk(n.Path, next)
		}
		for _, k := range sortedKeys(n.Named) {
			if n.Named[k] != n.ID {
				walk(n.Named[k], next)
			}
		}
		for _, p := range n.Patterns {
			walk(p, next)
		}
		if n.Wildcard != "" {
			walk(n.Wildcard, next)
		}
	}
	for _, h := range sortedKeys(v.Domains) {
		walk(v.Domains[h], 0)
	}
	// Slots no registered domain covers, and internal slots (reached only
	// by error rules), after the tree.
	var rest []string
	for id, s := range t.Slots {
		if !seen[id] {
			rest = append(rest, id)
			_ = s
		}
	}
	sort.Strings(rest)
	for _, id := range rest {
		s := t.Slots[id]
		if ingressUnder(s.Address, under) {
			rows = append(rows, []any{ingressSlotLabel(s), s.Kind, ingressSlotState(v, permits, s), ingressOwner(s.Owner, s.Auto), ingressEntries(s), s.ID, s.Revision})
		}
	}
	return rows
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ingressUnder reports whether a is at or below under (nil: everything).
func ingressUnder(a tree.Address, under *tree.Address) bool {
	if under == nil {
		return true
	}
	if a.Host != under.Host && !strings.HasSuffix(a.Host, "."+under.Host) {
		return false
	}
	if a.Host == under.Host && len(under.Ports) != 0 && !slices.Equal(a.Ports, under.Ports) {
		return false
	}
	return under.Path == "/" || a.Path == under.Path || strings.HasPrefix(a.Path, under.Path+"/")
}

// ingressCovers reports whether mappable a is above addr (the line of an
// ancestor of the asked address).
func ingressCovers(a, addr tree.Address) bool {
	if addr.Host != a.Host && !strings.HasSuffix(addr.Host, "."+a.Host) {
		return false
	}
	return a.Path == "" || a.Path == "/" || addr.Path == a.Path || strings.HasPrefix(addr.Path, a.Path+"/")
}

func ingressNodeLabel(n *tree.Node) string {
	switch n.Kind {
	case tree.PointPort:
		if k := n.Address.PortKey(); k != "" {
			return ":" + k
		}
		return ":80,443"
	case tree.PointPath:
		return n.Address.Path
	}
	label := n.Address.Host
	if n.Point != nil && len(n.Point.Aliases) != 0 {
		label += " (aliases " + strings.Join(n.Point.Aliases, ",") + ")"
	}
	return label
}

// ingressPlacement is a point's placement as `ingress placement set --on`
// takes it, or "" when it has none.
func ingressPlacement(p *tree.Point) string {
	if p == nil || len(p.Placement) == 0 {
		return ""
	}
	var out []string
	for _, pl := range p.Placement {
		if pl.Gateway == "" {
			out = append(out, pl.Node)
		} else {
			out = append(out, pl.Node+":"+pl.Gateway)
		}
	}
	return " (placement " + strings.Join(out, ",") + ")"
}

func ingressSlotLabel(s tree.Slot) string {
	if s.Internal {
		return s.Address.Host + " internal " + s.Name
	}
	return s.Address.String()
}

func ingressPointState(p *tree.Point) string {
	switch {
	case p == nil:
		return "-"
	case p.Pending:
		return "pending"
	case p.Off:
		return "off"
	case p.Reserved:
		return "reserved"
	}
	return "on"
}

func ingressPointOwner(p *tree.Point) string {
	if p == nil {
		return "-"
	}
	return ingressOwner(p.Owner, p.Auto)
}

func ingressPointRevision(p *tree.Point) any {
	if p == nil {
		return "-"
	}
	return p.Revision
}

func ingressOwner(o tree.Owner, auto *tree.Auto) string {
	out := o.Kind
	switch o.Kind {
	case tree.OwnerTenant:
		out = o.Tenant
	case tree.OwnerApp:
		out = o.Tenant + "/" + o.App
	}
	if auto != nil {
		out += " (auto " + auto.By + ")"
	}
	return out
}

// ingressSlotState is the slot's voted state, or the state of the first
// mappable above it that stops it (pending, off).
func ingressSlotState(v *tree.View, permits map[string]string, s tree.Slot) string {
	if why, no := permits[s.ID]; no {
		return "no permit: " + why
	}
	for id := v.SlotParent[s.ID]; id != ""; {
		n, ok := v.Nodes[id]
		if !ok {
			break
		}
		if p := n.Point; p != nil && (p.Pending || p.Off) {
			return ingressPointState(p) + " above"
		}
		id = n.Parent
	}
	if s.Off {
		return "off"
	}
	if s.Kind == tree.SlotBalance && !slices.ContainsFunc(s.Entries, func(e tree.Entry) bool { return !e.Off }) {
		return "no entry on"
	}
	return "on"
}

func ingressEntries(s tree.Slot) string {
	switch s.Kind {
	case tree.SlotStatic:
		if s.Static != nil {
			return "static " + strconv.Itoa(s.Static.Status)
		}
	case tree.SlotRedirect:
		if s.Redirect != nil {
			return "redirect " + s.Redirect.To
		}
	}
	parts := make([]string, 0, len(s.Entries))
	for _, e := range s.Entries {
		p := ingressTargetText(e.Target)
		if e.Weight != 0 {
			p += " w" + strconv.Itoa(int(e.Weight))
		}
		if e.Off {
			p += " (off)"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// ingressTargetText is the KIND/NAME[/SERVICE][:PORT] form --target and
// --entry read.
func ingressTargetText(t tree.Target) string {
	out := t.Kind + "/" + t.Name
	if t.Service != "" {
		out += "/" + t.Service
	}
	if t.Port != 0 {
		out += ":" + strconv.Itoa(int(t.Port))
	}
	return out
}

// parseIngressTarget reads KIND/NAME[/SERVICE][:PORT]; an app or
// standalone target belongs to tenant.
func parseIngressTarget(text, tenant string) (tree.Target, error) {
	rest, port, hasPort := strings.Cut(text, ":")
	var t tree.Target
	if hasPort {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return t, cli.Usagef("target %q: bad port", text)
		}
		t.Port = uint16(n)
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || len(parts) > 3 || parts[1] == "" {
		return t, cli.Usagef("target %q: write KIND/NAME[/SERVICE][:PORT], such as app/shop/api:8080 or cluster-app/web", text)
	}
	t.Kind, t.Name = parts[0], parts[1]
	if len(parts) == 3 {
		t.Service = parts[2]
	}
	switch t.Kind {
	case tree.TargetApp, tree.TargetStandalone:
		if tenant == control.IngressClusterScope {
			return t, cli.Usagef("target %q: an app or standalone target needs --tenant", text)
		}
		t.Tenant = tenant
	case tree.TargetRegistry, tree.TargetClusterApp:
		if t.Service != "" {
			return t, cli.Usagef("target %q: a %s target has no service", text, t.Kind)
		}
	default:
		return t, cli.Usagef("target %q: kind is app, standalone, registry or cluster-app", text)
	}
	return t, nil
}

// ingressEntryID reads --entry: an entry ID (e-…) or a target.
func ingressEntryID(text, tenant string) (string, error) {
	if strings.HasPrefix(text, "e-") {
		return text, nil
	}
	t, err := parseIngressTarget(text, tenant)
	if err != nil {
		return "", err
	}
	return tree.EntryID(t), nil
}

func parseRotation(text string) (*tree.Rotation, error) {
	if text == "" {
		return nil, nil
	}
	method, key, _ := strings.Cut(text, ":")
	switch method {
	case "round-robin", "weighted", "least-request", "random", "failover":
		if key != "" {
			return nil, cli.Usagef("--rotation %s takes no key", method)
		}
	case "hash":
		if key == "" {
			return nil, cli.Usagef("--rotation hash needs a key, such as hash:cookie:session")
		}
	default:
		return nil, cli.Usagef("--rotation is round-robin, weighted, least-request, hash:KEY, random or failover")
	}
	return &tree.Rotation{Method: method, Key: key}, nil
}

// ingressTreeCodeText is the wording of each INGRESS_* refusal
// (tree/codes.go is the one list).
var ingressTreeCodeText = map[tree.Code]string{
	tree.CodeInvalid:          "the change is not valid",
	tree.CodeOpNotAllowed:     "this kind of place does not take that change",
	tree.CodeSlotIsTarget:     "the slot holds a target; nothing can hang under it",
	tree.CodeSlotTaken:        "another slot or app already holds this address",
	tree.CodeSlotUnknown:      "there is no slot or entry here",
	tree.CodeSlotInUse:        "an error rule still sends to this slot; remove the rule in the same change",
	tree.CodeManualConflict:   "a slot made by hand is in the way of what the app.yaml builds; change that slot or the app.yaml",
	tree.CodeAutoOwned:        "an app.yaml built this slot; change the app.yaml (here only enable, disable and switch)",
	tree.CodeHostConflict:     "the host's lines disagree (aliases)",
	tree.CodeMappableReserved: "the place is reserved for the cluster (such as /.well-known/acme-challenge)",
	tree.CodeRoutableUnknown:  "a node of the cluster does not know this Routable kind",
	tree.CodeConfigUnknown:    "the Routable does not know a rule of its config",
	tree.CodePortOverlap:      "the port group overlaps another group of the host",
	tree.CodePortSecurity:     "the port is secured in one group and plain in another",
	tree.CodePortProtocol:     "the port's protocols differ between groups",
	tree.CodePortNotListened:  "no ingress node listens on that port",
	tree.CodeDomainUnknown:    "no registered domain covers the host; add it with 'sfcli ingress domain add'",
	tree.CodeNotOwner:         "you do not own this place (or the host waits for approval)",
	tree.CodePlacementInvalid: "the placement names a node or gateway wrongly (each place: a node ID and/or external|local, at most 64, no repeats)",
	tree.CodePatternChild:     "a pattern slot cannot have places under it",
	tree.CodeStale:            "the tree changed since it was read; run the command again",
}

// ingressPlanError turns a refused plan into the error the person sees.
func ingressPlanError(p api.IngressTreePlanReply) error {
	text, ok := ingressTreeCodeText[tree.Code(p.Code)]
	if !ok {
		text = "refused"
	}
	msg := p.Code + ": " + text
	if p.At != "" {
		msg += " (at " + p.At + ")"
	}
	if p.Why != "" {
		msg += ": " + p.Why
	}
	return errors.New(msg)
}

// sendIngressTree plans the change, prints what it touches and sends it.
func (g *globals) sendIngressTree(c *cli.Context, s *session, id cli.IDFlag, action string, v control.IngressTreeChange, expected uint64, impact string) error {
	ctx, cancel := g.Deadline(c)
	plan, err := s.Client.IngressTreePlan(ctx, s.Target, s.Stored.Session, action, v, expected)
	cancel()
	if err != nil {
		return err
	}
	if plan.Code != "" {
		return ingressPlanError(plan)
	}
	for _, w := range plan.Warnings {
		fmt.Fprintln(c.Err, "warning: "+w)
	}
	impact += fmt.Sprintf(" (%d record(s); tree revision %d)", len(plan.Changed), plan.Revision)
	return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "ingress " + control.IngressTreeSummary(v), Action: action, Expected: expected, Payload: v})
}

// ingressSlotAt finds the slot ADDR (or --slot ID) names in the scope's
// tree; ok false when there is none.
func ingressSlotAt(t tree.Tree, addr, slot string) (tree.Slot, tree.Address, bool, error) {
	if slot != "" {
		s, ok := t.Slots[slot]
		if !ok {
			return tree.Slot{}, tree.Address{}, false, fmt.Errorf("no slot %s in this tree", slot)
		}
		return s, s.Address, true, nil
	}
	a, err := tree.ParseAddress(addr)
	if err != nil {
		return tree.Slot{}, tree.Address{}, false, cli.Usagef("ADDR %q: %v", addr, err)
	}
	s, ok := t.Slots[tree.SlotID(a, false, "")]
	return s, a, ok, nil
}

// slotPlace is ADDR or --slot, one of them.
type slotPlace struct {
	slot string
}

func (p *slotPlace) register(fs *flag.FlagSet) {
	fs.StringVar(&p.slot, "slot", "", "the slot `ID` instead of ADDR")
}

func (p *slotPlace) addr(args []string, verb string) (string, error) {
	switch {
	case p.slot != "" && len(args) == 0:
		return "", nil
	case p.slot == "" && len(args) == 1:
		return args[0], nil
	}
	return "", cli.Usagef("%s takes one ADDR or --slot ID", verb)
}

func (p *slotPlace) op(o tree.Op, addr string) tree.Op {
	if p.slot != "" {
		o.Slot = p.slot
	} else {
		o.Address = addr
	}
	return o
}

func ingressSlotCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "slot",
		Short: "Add, change, remove, enable or disable ingress slots",
		Sub: []*cli.Command{
			ingressSlotAddCommand(g),
			ingressSlotSetCommand(g),
			ingressSlotRemoveCommand(g),
			ingressSlotEnableCommand(g, true),
			ingressSlotEnableCommand(g, false),
			ingressSlotSwitchCommand(g),
		},
	}
}

// slotTargetFlags are a balance entry's target and settings.
type slotTargetFlags struct {
	target, network, health string
	weight                  uint
}

func (f *slotTargetFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.target, "target", "", "where requests go: `KIND/NAME[/SERVICE][:PORT]`, such as app/shop/api:8080, standalone/landing:80, or cluster-app/web")
	fs.StringVar(&f.network, "network", "", "the target's `network` (when its service has more than one)")
	fs.StringVar(&f.health, "health", "", "health check `path` of the target")
	fs.UintVar(&f.weight, "weight", 0, "entry `weight` for weighted rotation")
}

func (f *slotTargetFlags) entry(tenant string) (tree.Entry, error) {
	t, err := parseIngressTarget(f.target, tenant)
	if err != nil {
		return tree.Entry{}, err
	}
	if t.Kind == tree.TargetRegistry {
		// No ingress serves a registry from a balance entry: a registry is a
		// Routable at its authority (TLS ends there, then it re-encrypts).
		return tree.Entry{}, cli.Usagef("a registry is not a slot entry; place it with 'sfcli ingress registry set HOST[:PORT] --registry %s' (its authority; a port other than 443 is set secured too)", t.Name)
	}
	if f.weight > 1<<16 {
		return tree.Entry{}, cli.Usagef("--weight is at most 65536")
	}
	t.Network, t.Health = f.network, f.health
	return tree.Entry{Weight: uint32(f.weight), Target: t}, nil
}

func ingressSlotAddCommand(g *globals) *cli.Command {
	var (
		cluster, off, keepQuery bool
		target                  slotTargetFlags
		rotation, redirect      string
		static, status, recheck int
		contentType, bodyFile   string
		id                      cli.IDFlag
		revision                cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "add",
		Args:  "ADDR",
		Short: "Add a slot at an address, or another entry to its slot",
		Long: `Adds a slot at ADDR (host[:port,port][/path]; the path may end in a
pattern such as /static/* or be * for the rest of a branch). A slot holds
one of:
  --target ...      load balancing over entries (add more with add again)
  --static STATUS   a fixed reply (--content-type, --body-file up to 64KiB)
  --redirect URL    a redirect (--status 301|302|307|308, --keep-query)
When a balance slot is already at ADDR, --target adds an entry to it.
Slots an app.yaml built change only through the app.yaml.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			target.register(fs)
			fs.StringVar(&rotation, "rotation", "", "how the slot picks an entry: round-robin (default), weighted, least-request, hash:`KEY`, random or failover")
			fs.IntVar(&recheck, "recheck", 0, "`seconds` before a down backend is checked again, 10 to 300 (default 180)")
			fs.IntVar(&static, "static", 0, "reply with this HTTP `status`")
			fs.StringVar(&contentType, "content-type", "", "Content-Type of the static reply")
			fs.StringVar(&bodyFile, "body-file", "", "`file` with the static reply's body")
			fs.StringVar(&redirect, "redirect", "", "redirect to this `URL` ({host}, {path} and {rest} are filled)")
			fs.IntVar(&status, "status", 0, "redirect `status`: 301, 302 (default), 307 or 308")
			fs.BoolVar(&keepQuery, "keep-query", false, "keep the query string on the redirect")
			fs.BoolVar(&off, "off", false, "add the slot disabled")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("add takes one ADDR")
			}
			kinds := 0
			for _, set := range []bool{target.target != "", static != 0, redirect != ""} {
				if set {
					kinds++
				}
			}
			if kinds != 1 {
				return cli.Usagef("add needs exactly one of --target, --static and --redirect")
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			current, addr, exists, err := ingressSlotAt(r.View.Tree, args[0], "")
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			var v tree.SlotValue
			op := tree.Op{Address: addr.String()}
			impact := ""
			switch {
			case target.target != "":
				e, err := target.entry(scope)
				if err != nil {
					return err
				}
				if exists {
					if current.Kind != tree.SlotBalance || rotation != "" || off || recheck != 0 {
						return cli.Usagef("a %s slot is already at %s; only --target (another entry) can be added to a balance slot", current.Kind, addr)
					}
					op.Op = tree.OpEntryAdd
					op.Value, _ = json.Marshal(e)
					return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{op}}, expected,
						fmt.Sprintf("Add %s to the slot at %s.", ingressTargetText(e.Target), addr))
				}
				rot, err := parseRotation(rotation)
				if err != nil {
					return err
				}
				if recheck != 0 && (recheck < tree.RecheckMin || recheck > tree.RecheckMax) {
					return cli.Usagef("--recheck is 10 to 300 seconds")
				}
				v = tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{e}, Rotation: rot, Recheck: uint16(recheck)}
				impact = fmt.Sprintf("Add a slot at %s sending to %s.", addr, ingressTargetText(e.Target))
			case static != 0:
				if static < 100 || static > 599 {
					return cli.Usagef("--static takes an HTTP status from 100 to 599")
				}
				st := &tree.Static{Status: static, ContentType: contentType}
				if bodyFile != "" {
					body, err := os.ReadFile(bodyFile)
					if err != nil {
						return err
					}
					if len(body) > tree.StaticBodyMax {
						return cli.Usagef("--body-file is larger than 64KiB")
					}
					st.Body = body
				}
				v = tree.SlotValue{Kind: tree.SlotStatic, Static: st}
				impact = fmt.Sprintf("Add a slot at %s answering %d.", addr, static)
			default:
				switch status {
				case 0, 301, 302, 307, 308:
				default:
					return cli.Usagef("--status is 301, 302, 307 or 308")
				}
				v = tree.SlotValue{Kind: tree.SlotRedirect, Redirect: &tree.Redirect{To: redirect, Status: status, KeepQuery: keepQuery}}
				impact = fmt.Sprintf("Add a slot at %s redirecting to %s.", addr, redirect)
			}
			if exists {
				return fmt.Errorf("a %s slot is already at %s; remove it first ('sfcli ingress slot remove %s')", current.Kind, addr, addr)
			}
			if target.target == "" && (target.network != "" || target.health != "" || target.weight != 0 || rotation != "" || recheck != 0) {
				return cli.Usagef("--network, --health, --weight, --rotation and --recheck go with --target")
			}
			if static == 0 && (contentType != "" || bodyFile != "") || redirect == "" && (status != 0 || keepQuery) {
				return cli.Usagef("--content-type and --body-file go with --static; --status and --keep-query with --redirect")
			}
			v.Off = off
			op.Op = tree.OpSlotAdd
			op.Value, _ = json.Marshal(v)
			ops := []tree.Op{op}
			// A slot on a port group of its own (host:443/...) makes that
			// group; its 443 is secured as in the default group, so HTTPS
			// opens as written.
			group := tree.Address{Host: addr.Host, Ports: addr.Ports, Path: "/"}
			if _, known := r.View.Tree.Points[tree.PointID(tree.PointPort, group)]; len(addr.Ports) != 0 && !known && slices.Contains(addr.Ports, 443) {
				ports := make([]tree.Port, 0, len(addr.Ports))
				for _, n := range addr.Ports {
					ports = append(ports, tree.Port{Number: n, Secured: n == 443})
				}
				raw, _ := json.Marshal(tree.PortValue{Ports: ports})
				ops = append([]tree.Op{{Op: tree.OpPortAdd, Address: group.String(), Value: raw}}, ops...)
				impact += fmt.Sprintf(" Make the port group %s of %s with :443 secured.", portList(addr.Ports), addr.Host)
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: ops}, expected, impact)
		}),
	}
}

func ingressSlotSetCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		place    slotPlace
		rotation string
		entry    string
		weight   int
		order    int
		recheck  int
		limits   slotLimitFlags
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "set",
		Args:  "ADDR",
		Short: "Change a slot's limits, rotation, pattern order or recheck wait, or an entry's weight",
		Long: `Changes one slot made by hand: --rotation (how it picks an entry),
--order (where a pattern slot is tried among its siblings; lower first),
--recheck (seconds before a down backend is checked again, 10 to 300;
0 restores the default 180),
the limits of a request (--request-timeout, --idle, --response, --body, --requests;
a value not given stays; a slot without limits needs --requests and takes
app.yaml's defaults for the rest; --requests above the listener's bound
makes the gateway ignore the slot's limits; --no-limits removes them; see
'sfcli ingress limits'),
or --entry E --weight W (E is the entry's target, such as app/shop/api:8080,
or its ID). Slots an app.yaml built change only through the app.yaml.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			place.register(fs)
			fs.StringVar(&rotation, "rotation", "", "round-robin, weighted, least-request, hash:`KEY`, random or failover")
			fs.StringVar(&entry, "entry", "", "the `entry` whose weight changes")
			fs.IntVar(&weight, "weight", -1, "the entry's new `weight`")
			fs.IntVar(&order, "order", -1, "the pattern slot's `order`")
			fs.IntVar(&recheck, "recheck", -1, "`seconds` before a down backend is checked again, 10 to 300, or 0 for the default (180)")
			limits.register(fs)
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			addr, err := place.addr(args, "set")
			if err != nil {
				return err
			}
			if (entry == "") != (weight < 0) {
				return cli.Usagef("--entry and --weight go together")
			}
			limited := limits.none || limits.values()
			if rotation == "" && order < 0 && recheck < 0 && entry == "" && !limited {
				return cli.Usagef("set needs --rotation, --order, --recheck, a limit or --entry with --weight")
			}
			if recheck > 0 && (recheck < tree.RecheckMin || recheck > tree.RecheckMax) {
				return cli.Usagef("--recheck is 10 to 300 seconds, or 0 for the default")
			}
			if weight > 1<<16 {
				return cli.Usagef("--weight is at most 65536")
			}
			scope, err := ingressTreeScope(g, s, cluster)
			if err != nil {
				return err
			}
			r, err := g.readIngressTree(c, s, scope)
			if err != nil {
				return err
			}
			current, a, exists, err := ingressSlotAt(r.View.Tree, addr, place.slot)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("no slot at %s", a)
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			var ops []tree.Op
			var said []string
			if rotation != "" || order >= 0 || recheck >= 0 || limited {
				v := tree.SlotValue{Kind: current.Kind, Internal: current.Internal, Name: current.Name, Order: current.Order, Off: current.Off, Rotation: current.Rotation,
					Limits: current.Limits, Recheck: current.Recheck, Static: current.Static, Redirect: current.Redirect, Disabled: current.Disabled}
				if rotation != "" {
					if v.Rotation, err = parseRotation(rotation); err != nil {
						return err
					}
					said = append(said, "rotation "+rotation)
				}
				if order >= 0 {
					v.Order = order
					said = append(said, "order "+strconv.Itoa(order))
				}
				if recheck >= 0 {
					v.Recheck = uint16(recheck)
					said = append(said, "recheck "+strconv.Itoa(recheck)+"s")
				}
				if limited {
					raw, what, err := limits.apply(current.Limits)
					if err != nil {
						return err
					}
					v.Limits = raw
					said = append(said, what)
				}
				raw, _ := json.Marshal(v)
				ops = append(ops, place.op(tree.Op{Op: tree.OpSlotUpdate, Value: raw}, a.String()))
			}
			if entry != "" {
				eid, err := ingressEntryID(entry, scope)
				if err != nil {
					return err
				}
				i := slices.IndexFunc(current.Entries, func(e tree.Entry) bool { return e.ID == eid })
				if i < 0 {
					return fmt.Errorf("the slot at %s has no entry %s", a, entry)
				}
				e := current.Entries[i]
				e.Weight, e.Auto = uint32(weight), nil
				raw, _ := json.Marshal(e)
				ops = append(ops, place.op(tree.Op{Op: tree.OpEntryUpdate, Value: raw}, a.String()))
				said = append(said, fmt.Sprintf("weight of %s %d", ingressTargetText(e.Target), weight))
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: ops}, expected,
				fmt.Sprintf("Set %s on the slot at %s.", strings.Join(said, ", "), a))
		}),
	}
}

func ingressSlotRemoveCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		place    slotPlace
		entry    string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "remove",
		Args:  "ADDR",
		Short: "Remove a slot, or one entry of it",
		Long: `Removes the slot at ADDR (made by hand) and stops its traffic; with
--entry E only that entry. To stop traffic but keep the slot, use
'sfcli ingress slot disable'.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			place.register(fs)
			fs.StringVar(&entry, "entry", "", "only this `entry` (its target or ID)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the tree of the scope is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			addr, err := place.addr(args, "remove")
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
			_, a, exists, err := ingressSlotAt(r.View.Tree, addr, place.slot)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("no slot at %s", a)
			}
			expected, err := revision.Resolve(func() (uint64, error) { return r.View.Roots[scope], nil })
			if err != nil {
				return err
			}
			op, impact := tree.Op{Op: tree.OpSlotRemove}, fmt.Sprintf("Remove the slot at %s; its traffic stops.", a)
			if entry != "" {
				eid, err := ingressEntryID(entry, scope)
				if err != nil {
					return err
				}
				op, impact = tree.Op{Op: tree.OpEntryRemove, Entry: eid}, fmt.Sprintf("Remove entry %s from the slot at %s.", entry, a)
			}
			return g.sendIngressTree(c, s, id, control.IngressTreeChangeAction, control.IngressTreeChange{Scope: scope, Ops: []tree.Op{place.op(op, a.String())}}, expected, impact)
		}),
	}
}

// slotControl sends enable, disable or switch at the slot's own revision,
// so a deploy rewriting the tree does not make it fail.
func (g *globals) slotControl(c *cli.Context, s *session, cluster bool, place slotPlace, args []string, verb string, revision cli.RevisionFlag, id cli.IDFlag, build func(scope string, slot tree.Slot, a tree.Address) (tree.Op, string, error)) error {
	addr, err := place.addr(args, verb)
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
	slot, a, exists, err := ingressSlotAt(r.View.Tree, addr, place.slot)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("no slot at %s", a)
	}
	expected, err := revision.Resolve(func() (uint64, error) { return slot.Revision, nil })
	if err != nil {
		return err
	}
	op, impact, err := build(scope, slot, a)
	if err != nil {
		return err
	}
	op.Slot = slot.ID
	return g.sendIngressTree(c, s, id, control.IngressSlotControlAction, control.IngressTreeChange{Scope: scope, Slot: slot.ID, Ops: []tree.Op{op}}, expected, impact)
}

func ingressSlotEnableCommand(g *globals, on bool) *cli.Command {
	var (
		cluster  bool
		place    slotPlace
		entry    string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	verb, short := "enable", "Open a slot (or one entry of it) to traffic"
	if !on {
		verb, short = "disable", "Stop a slot's (or one entry's) traffic and keep it"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "ADDR",
		Short: short,
		Long: `Turns the slot at ADDR on or off by a voted change; with --entry E only
that entry. A disabled slot keeps its place and everything under it stops
(404 by default). Slots an app.yaml built can be turned on and off too.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			place.register(fs)
			fs.StringVar(&entry, "entry", "", "only this `entry` (its target or ID)")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the slot is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			return g.slotControl(c, s, cluster, place, args, verb, revision, id, func(scope string, slot tree.Slot, a tree.Address) (tree.Op, string, error) {
				raw, _ := json.Marshal(tree.EnableValue{On: on})
				op := tree.Op{Op: tree.OpEnable, Value: raw}
				what := "the slot at " + a.String()
				if entry != "" {
					eid, err := ingressEntryID(entry, scope)
					if err != nil {
						return op, "", err
					}
					op.Entry, what = eid, "entry "+entry+" of the slot at "+a.String()
				}
				if on {
					return op, "Enable " + what + ".", nil
				}
				return op, "Disable " + what + "; its traffic stops.", nil
			})
		}),
	}
}

func ingressSlotSwitchCommand(g *globals) *cli.Command {
	var (
		cluster  bool
		place    slotPlace
		offList  string
		onList   string
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "switch",
		Args:  "ADDR",
		Short: "Turn some entries of a slot off and others on in one change",
		Long: `Moves a slot's traffic in one voted change, such as to a new app:
  sfcli ingress slot switch shop.example.com/api --off app/shop/api:8080 --on app/shop-next/api:8080
--off and --on take comma-separated entries (targets or IDs).`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&cluster, "cluster", false, "in the cluster's tree (system administrators)")
			place.register(fs)
			fs.StringVar(&offList, "off", "", "comma-separated `entries` to turn off")
			fs.StringVar(&onList, "on", "", "comma-separated `entries` to turn on")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the slot is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if offList == "" && onList == "" {
				return cli.Usagef("switch needs --off, --on or both")
			}
			return g.slotControl(c, s, cluster, place, args, "switch", revision, id, func(scope string, slot tree.Slot, a tree.Address) (tree.Op, string, error) {
				var v tree.SwitchValue
				for _, l := range []struct {
					text string
					into *[]string
				}{{offList, &v.Off}, {onList, &v.On}} {
					if l.text == "" {
						continue
					}
					for _, e := range strings.Split(l.text, ",") {
						eid, err := ingressEntryID(strings.TrimSpace(e), scope)
						if err != nil {
							return tree.Op{}, "", err
						}
						*l.into = append(*l.into, eid)
					}
				}
				raw, _ := json.Marshal(v)
				return tree.Op{Op: tree.OpSwitch, Value: raw}, fmt.Sprintf("Switch the slot at %s: off %s, on %s.", a, orNone(offList), orNone(onList)), nil
			})
		}),
	}
}

// ingressAutoStatusNotes says, after the table, which apps' x-sfc.ingress
// lines are not in the tree and why.
func ingressAutoStatusNotes(c *cli.Context, status map[string]control.IngressTreeAutoStatus) {
	for _, key := range sortedKeys(status) {
		st := status[key]
		if st.Code == "" {
			continue
		}
		why := st.Code
		if hint, ok := ingressTreeCodeText[tree.Code(st.Code)]; ok {
			why += ": " + hint
		}
		fmt.Fprintf(c.Err, "app %s: its x-sfc.ingress lines are not in the tree (%s)\n", key, why)
	}
}
