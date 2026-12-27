// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/dnsrecords"
)

// sfcli dns records: the records the cluster keeps for a registered domain
// (control/dns-records). The web sends the same changes; publishing them to
// the DNS provider is sfc-web's work, so these commands only change the book.

const (
	dnsRecordsDefaultTTL = 300
	dnsRecordsDefaultMX  = 10
	dnsRecordsPublished  = "sfc-web publishes these records to the DNS provider; nothing goes out while no provider is connected."
)

func dnsRecordsCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "records",
		Short: "Show and change the DNS records the cluster keeps for a domain",
		Long: `A domain's records are kept by the cluster: a record is a name and a kind
(host-v4, host-v6, cname, txt or mx) with one or more values. A value is
written by hand (--value) or taken from a node's external addresses (--node,
system administrators). A record is found by its name and kind; "@" is the
domain itself. Records are never typed with an ID.

sfc-web publishes the records to the DNS provider. These commands change what
the cluster keeps; nothing goes out while no provider is connected.`,
		Sub: []*cli.Command{
			dnsRecordsListCommand(g),
			dnsRecordsSetCommand(g),
			dnsRecordsRemoveCommand(g),
			{
				Name:  "slot",
				Short: "Add or remove one value of a record",
				Sub:   []*cli.Command{dnsRecordsSlotAddCommand(g), dnsRecordsSlotRemoveCommand(g)},
			},
			dnsRecordsClearCommand(g),
		},
	}
}

// dnsRecordKind checks the kind a person typed.
func dnsRecordKind(s string) (string, error) {
	switch s {
	case dnsrecords.KindHostV4, dnsrecords.KindHostV6, dnsrecords.KindCNAME, dnsrecords.KindTXT, dnsrecords.KindMX:
		return s, nil
	}
	return "", cli.Usagef("KIND %q is not host-v4, host-v6, cname, txt or mx", s)
}

// dnsRecordName is the name as the book keeps it: lower case, "@" for the
// domain itself.
func dnsRecordName(s string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(s))
	if n == "" {
		return "", cli.Usagef("NAME is empty (use @ for the domain itself)")
	}
	return n, nil
}

var dnsRecordIDKinds = map[string]string{
	dnsrecords.KindHostV4: "a", dnsrecords.KindHostV6: "aaaa", dnsrecords.KindCNAME: "cname",
	dnsrecords.KindTXT: "txt", dnsrecords.KindMX: "mx",
}

// dnsRecordID makes a record's ID from its name and kind the way the web
// does: <name part>-<kind part>, at most 32 bytes, -2, -3 ... when taken.
func dnsRecordID(name, kind string, taken []string) string {
	part := "apex"
	if n := strings.ToLower(strings.TrimSpace(name)); n != "@" && n != "" {
		if strings.HasPrefix(n, "*") && (len(n) == 1 || n[1] == '.') {
			n = "wildcard" + n[1:]
		}
		var b strings.Builder
		dash := false
		for _, r := range n {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				b.WriteRune(r)
				dash = false
				continue
			}
			if !dash {
				b.WriteByte('-')
			}
			dash = true
		}
		if p := strings.Trim(b.String(), "-"); p != "" {
			part = p
		}
	}
	tail := dnsRecordIDKinds[kind]
	make := func(suffix string) string {
		room := 32 - len(tail) - 1 - len(suffix)
		head := part
		if len(head) > room {
			head = strings.TrimRight(head[:room], "-")
		}
		return head + "-" + tail + suffix
	}
	id := make("")
	for i := 2; slices.Contains(taken, id); i++ {
		id = make("-" + strconv.Itoa(i))
	}
	return id
}

// dnsSlotID is the first free s1, s2, ...
func dnsSlotID(taken []string) string {
	for i := 1; ; i++ {
		if id := "s" + strconv.Itoa(i); !slices.Contains(taken, id) {
			return id
		}
	}
}

func dnsSlotText(s dnsrecords.Slot) string {
	var v string
	if s.SourceNode != nil {
		v = "node " + *s.SourceNode
	} else if s.SourceText != nil {
		v = *s.SourceText
	}
	if s.Priority != nil {
		v += " (priority " + strconv.Itoa(int(*s.Priority)) + ")"
	}
	return v
}

// sameSlotValue is whether two slots give the same value (IDs aside).
func sameSlotValue(a, b dnsrecords.Slot) bool {
	if (a.SourceNode == nil) != (b.SourceNode == nil) || (a.SourceText == nil) != (b.SourceText == nil) || (a.Priority == nil) != (b.Priority == nil) {
		return false
	}
	return (a.SourceNode == nil || *a.SourceNode == *b.SourceNode) &&
		(a.SourceText == nil || *a.SourceText == *b.SourceText) &&
		(a.Priority == nil || *a.Priority == *b.Priority)
}

// setInt is an integer option that knows whether it was given, so that 0 is
// a value and not "left out".
type setInt struct {
	v   int
	set bool
}

func (f *setInt) String() string { return strconv.Itoa(f.v) }
func (f *setInt) Set(s string) error {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return fmt.Errorf("not a number")
	}
	f.v, f.set = int(n), true
	return nil
}

// ttlFlag checks a given --ttl against the range the cluster accepts.
func ttlFlag(f setInt) (uint32, error) {
	if !f.set {
		return 0, nil
	}
	if f.v < dnsrecords.MinTTL || f.v > dnsrecords.MaxTTL {
		return 0, cli.Usagef("--ttl is %d to %d seconds", dnsrecords.MinTTL, dnsrecords.MaxTTL)
	}
	return uint32(f.v), nil
}

// dnsValueFlags are the values of a record: --value and --node, repeatable,
// and the priority of an mx value.
type dnsValueFlags struct {
	values, nodes stringList
	priority      setInt
}

func (d *dnsValueFlags) register(fs *flag.FlagSet) {
	fs.Var(&d.values, "value", "a value written by hand (repeat for more)")
	fs.Var(&d.nodes, "node", "a value taken from this `node`'s external addresses (host-v4 and host-v6; system administrators; repeat for more)")
	fs.Var(&d.priority, "priority", "priority of an mx value, 0 to 65535 (default 10); with slot remove it picks among values that differ only in priority")
}

// slots are the values as slots without IDs. kind decides what is allowed.
func (d *dnsValueFlags) slots(kind string) ([]dnsrecords.Slot, error) {
	if len(d.values)+len(d.nodes) == 0 {
		return nil, cli.Usagef("give at least one --value or --node")
	}
	if len(d.nodes) != 0 && kind != dnsrecords.KindHostV4 && kind != dnsrecords.KindHostV6 {
		return nil, cli.Usagef("--node only works for host-v4 and host-v6 records")
	}
	var prio *uint16
	switch {
	case kind == dnsrecords.KindMX:
		p := dnsRecordsDefaultMX
		if d.priority.set {
			p = d.priority.v
		}
		if p < 0 || p > 65535 {
			return nil, cli.Usagef("--priority is 0 to 65535")
		}
		v := uint16(p)
		prio = &v
	case d.priority.set:
		return nil, cli.Usagef("--priority only works for mx records")
	}
	var out []dnsrecords.Slot
	for _, v := range d.values {
		v := v
		out = append(out, dnsrecords.Slot{Manual: true, SourceText: &v, Priority: prio})
	}
	for _, n := range d.nodes {
		n := n
		out = append(out, dnsrecords.Slot{SourceNode: &n, Priority: prio})
	}
	return out, nil
}

// dnsRecordsDoc is one domain's document as read now.
type dnsRecordsDoc struct {
	view control.DNSRecordsView
}

func (d dnsRecordsDoc) revision() uint64 {
	if d.view.Doc == nil {
		return 0
	}
	return d.view.Doc.Revision
}

func (d dnsRecordsDoc) records() dnsrecords.Records {
	if d.view.Doc == nil {
		return nil
	}
	return d.view.Doc.Records
}

func (d dnsRecordsDoc) find(name, kind string) (dnsrecords.Record, bool) {
	for _, r := range d.records() {
		if strings.EqualFold(r.Name, name) && r.Kind == kind {
			return r, true
		}
	}
	return dnsrecords.Record{}, false
}

func (g *globals) readDNSRecords(c *cli.Context, s *session, domain string) (dnsRecordsDoc, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	v, err := s.Client.DNSRecords(ctx, s.Target, s.Stored.Session, control.DNSRecordsQuery{Domain: domain})
	if err != nil {
		return dnsRecordsDoc{}, err
	}
	if v.Left {
		return dnsRecordsDoc{}, fmt.Errorf("the records of %s belong to an earlier owner of the domain; clear them with: sfcli dns records clear %s", domain, domain)
	}
	return dnsRecordsDoc{view: v}, nil
}

// dnsRecordsChange plans one change, and with --plan stops there, else asks
// and sends it.
func (g *globals) dnsRecordsChange(c *cli.Context, s *session, id cli.IDFlag, planOnly, confirmed bool, action string, ch control.DNSRecordsChange, expected uint64, impact, summary string) error {
	ctx, cancel := g.Deadline(c)
	plan, err := s.Client.DNSRecordsPlan(ctx, s.Target, s.Stored.Session, control.DNSRecordsPlanQuery{Action: action, Change: ch, Expected: expected})
	cancel()
	if err != nil {
		return err
	}
	if plan.Code != "" {
		msg := plan.Code
		if plan.At != "" {
			msg += " at " + plan.At
		}
		if plan.Why != "" {
			msg += ": " + plan.Why
		}
		return fmt.Errorf("refused: %s", msg)
	}
	if planOnly {
		return cli.Print(c.Out, g.output.Format(), map[string]any{"plan": true, "revision": plan.Revision}, func() cli.Rows {
			t := cli.Rows{Header: []string{"plan", "records revision"}}
			t.Add("would be applied", plan.Revision)
			return t
		})
	}
	fmt.Fprintln(c.Err, dnsRecordsPublished)
	opID := id.Get()
	if confirmed {
		// The person already typed the domain's name; no second question.
		fmt.Fprintln(c.Err, impact)
		fmt.Fprintf(c.Err, "Operation %s\n", opID)
		result, err := g.send(c, s, change{ID: opID, Summary: summary, Action: action, Expected: expected, Payload: ch})
		if err != nil {
			return err
		}
		return printApplied(c, g, opID, result)
	}
	return g.sendAndPrint(c, s, impact, change{ID: opID, Summary: summary, Action: action, Expected: expected, Payload: ch})
}

func dnsRecordsUnchanged(c *cli.Context, g *globals, what string) error {
	return cli.Print(c.Out, g.output.Format(), map[string]any{"state": "unchanged"}, func() cli.Rows {
		t := cli.Rows{Header: []string{"state"}}
		t.Add("unchanged: " + what)
		return t
	})
}

type dnsRecordsListRow struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	TTL        uint32   `json:"ttl"`
	ID         string   `json:"id"`
	Values     []string `json:"values"`
	Unresolved []string `json:"unresolved,omitempty"`
}

func dnsRecordsListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Args:  "[DOMAIN]",
		Short: "List a domain's records (no DOMAIN: the domains that have records)",
		Long: `With a DOMAIN, lists its records with each value as it resolves now (a
value taken from a node shows the node's external addresses). Without one,
lists the domains that have records and how many. IDs show only with -o json.`,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) > 1 {
				return cli.Usagef("list takes at most one DOMAIN")
			}
			domain := ""
			if len(args) == 1 {
				domain = strings.ToLower(args[0])
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v, err := s.Client.DNSRecords(ctx, s.Target, s.Stored.Session, control.DNSRecordsQuery{Domain: domain})
			if err != nil {
				return err
			}
			if domain == "" {
				return cli.Print(c.Out, g.output.Format(), v.Summary, func() cli.Rows {
					t := cli.Rows{Header: []string{"domain", "records", "unresolved", "note"}}
					for _, d := range v.Summary {
						note := ""
						if d.Left {
							note = "left its domain"
						}
						t.Add(d.Domain, d.Records, d.Unresolved, note)
					}
					return t
				})
			}
			var rows []dnsRecordsListRow
			if v.Doc != nil {
				for _, r := range v.Doc.Records {
					row := dnsRecordsListRow{Name: r.Name, Kind: r.Kind, TTL: r.TTL, ID: r.ID}
					for _, sl := range r.Slots {
						res := v.Slots[r.ID+"/"+sl.ID]
						row.Values = append(row.Values, res.Resolved...)
						if res.Unresolved != "" {
							row.Unresolved = append(row.Unresolved, dnsSlotText(sl)+": "+res.Unresolved)
						}
					}
					rows = append(rows, row)
				}
			}
			if v.Left {
				fmt.Fprintf(c.Err, "note: these records belong to an earlier owner of %s; clear them with: sfcli dns records clear %s\n", domain, domain)
			}
			return cli.Print(c.Out, g.output.Format(), map[string]any{"domain": domain, "revision": dnsRecordsDoc{view: v}.revision(), "records": rows}, func() cli.Rows {
				t := cli.Rows{Header: []string{"name", "kind", "ttl", "values", "unresolved"}}
				for _, r := range rows {
					t.Add(r.Name, r.Kind, r.TTL, strings.Join(r.Values, ", "), strings.Join(r.Unresolved, "; "))
				}
				return t
			})
		}),
	}
}

func dnsRecordsSetCommand(g *globals) *cli.Command {
	var (
		vals     dnsValueFlags
		ttl      setInt
		replace  bool
		planOnly bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "set",
		Args:  "DOMAIN NAME KIND",
		Short: "Create a record, or give an existing one exactly these values",
		Long: `Creates the record NAME of KIND in DOMAIN, or replaces the values of the one
that is there: afterwards it has exactly the values given. If a value taken
from a node would be dropped, the command refuses and lists it unless
--replace is given. The same content again changes nothing ("unchanged").
KIND is host-v4, host-v6, cname, txt or mx; NAME @ is the domain itself.
The TTL of a new record is 300 seconds; an existing record keeps its TTL
unless --ttl is given.

--plan checks the change on the server and writes nothing.`,
		Flags: func(fs *flag.FlagSet) {
			vals.register(fs)
			fs.Var(&ttl, "ttl", "time to live in `seconds`, 5 to 3600")
			fs.BoolVar(&replace, "replace", false, "also drop the values taken from nodes that are not given again")
			fs.BoolVar(&planOnly, "plan", false, "check the change and show the result; write nothing")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the domain's records are still at this `revision` (default: the one just read)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 3 {
				return cli.Usagef("set takes DOMAIN NAME KIND")
			}
			domain := strings.ToLower(args[0])
			name, err := dnsRecordName(args[1])
			if err != nil {
				return err
			}
			kind, err := dnsRecordKind(args[2])
			if err != nil {
				return err
			}
			ttlSet, err := ttlFlag(ttl)
			if err != nil {
				return err
			}
			want, err := vals.slots(kind)
			if err != nil {
				return err
			}
			doc, err := g.readDNSRecords(c, s, domain)
			if err != nil {
				return err
			}
			expected, err := revision.Resolve(func() (uint64, error) { return doc.revision(), nil })
			if err != nil {
				return err
			}
			cur, exists := doc.find(name, kind)
			rec := dnsrecords.Record{Name: name, Kind: kind, TTL: dnsRecordsDefaultTTL}
			if ttl.set {
				rec.TTL = ttlSet
			}
			summary := "dns records set " + domain + " " + name + " " + kind
			if !exists {
				var taken []string
				for _, r := range doc.records() {
					taken = append(taken, r.ID)
				}
				rec.ID = dnsRecordID(name, kind, taken)
				for i := range want {
					want[i].ID = dnsSlotID(slotIDs(want[:i]))
				}
				rec.Slots = want
				return g.dnsRecordsChange(c, s, id, planOnly, false, control.DNSRecordAddAction,
					control.DNSRecordsChange{Domain: domain, Record: &rec}, expected,
					fmt.Sprintf("Add the %s record %s in %s with %d value(s).", kind, name, domain, len(want)), summary)
			}
			// Keep the IDs of the values that stay; new ones take free IDs.
			rec.ID = cur.ID
			if !ttl.set {
				rec.TTL = cur.TTL
			}
			taken := slotIDs(cur.Slots)
			used := map[string]bool{}
			for i := range want {
				for _, old := range cur.Slots {
					if !used[old.ID] && sameSlotValue(old, want[i]) {
						want[i].ID, used[old.ID] = old.ID, true
						break
					}
				}
			}
			for i := range want {
				if want[i].ID == "" {
					want[i].ID = dnsSlotID(append(taken, slotIDs(want)...))
				}
			}
			dropped := droppedNodeValues(cur.Slots, used)
			if len(dropped) != 0 && !replace {
				return fmt.Errorf("the record has values taken from nodes that this would drop: %s; give them again (--node) or add --replace", strings.Join(dropped, ", "))
			}
			rec.Slots = want
			if rec.TTL == cur.TTL && len(want) == len(cur.Slots) && !slices.ContainsFunc(want, func(w dnsrecords.Slot) bool { return !used[w.ID] }) {
				return dnsRecordsUnchanged(c, g, name+" "+kind+" in "+domain)
			}
			return g.dnsRecordsChange(c, s, id, planOnly, false, control.DNSRecordSetAction,
				control.DNSRecordsChange{Domain: domain, Record: &rec}, expected,
				fmt.Sprintf("Set the %s record %s in %s to %d value(s).", kind, name, domain, len(want)), summary)
		}),
	}
}

// droppedNodeValues are the values taken from a node that the new content
// does not keep (used holds the IDs of the old slots that stay).
func droppedNodeValues(old []dnsrecords.Slot, used map[string]bool) []string {
	var out []string
	for _, sl := range old {
		if !used[sl.ID] && sl.SourceNode != nil {
			out = append(out, dnsSlotText(sl))
		}
	}
	return out
}

func slotIDs(s []dnsrecords.Slot) []string {
	var out []string
	for _, x := range s {
		if x.ID != "" {
			out = append(out, x.ID)
		}
	}
	return out
}

func dnsRecordsRemoveCommand(g *globals) *cli.Command {
	var (
		planOnly bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "remove",
		Args:  "DOMAIN NAME KIND",
		Short: "Remove a record",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&planOnly, "plan", false, "check the change and show the result; write nothing")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the domain's records are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 3 {
				return cli.Usagef("remove takes DOMAIN NAME KIND")
			}
			domain := strings.ToLower(args[0])
			name, err := dnsRecordName(args[1])
			if err != nil {
				return err
			}
			kind, err := dnsRecordKind(args[2])
			if err != nil {
				return err
			}
			doc, err := g.readDNSRecords(c, s, domain)
			if err != nil {
				return err
			}
			rec, ok := doc.find(name, kind)
			if !ok {
				return fmt.Errorf("%s has no %s record %s", domain, kind, name)
			}
			expected, err := revision.Resolve(func() (uint64, error) { return doc.revision(), nil })
			if err != nil {
				return err
			}
			return g.dnsRecordsChange(c, s, id, planOnly, false, control.DNSRecordRemoveAction,
				control.DNSRecordsChange{Domain: domain, RecordID: rec.ID}, expected,
				fmt.Sprintf("Remove the %s record %s from %s.", kind, name, domain), "dns records remove "+domain+" "+name+" "+kind)
		}),
	}
}

func dnsRecordsSlotAddCommand(g *globals) *cli.Command {
	var (
		vals     dnsValueFlags
		planOnly bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "add",
		Args:  "DOMAIN NAME KIND",
		Short: "Add one value to an existing record",
		Long:  "Adds the value given by --value or --node to the record NAME of KIND. A value the record already has changes nothing.",
		Flags: func(fs *flag.FlagSet) {
			vals.register(fs)
			fs.BoolVar(&planOnly, "plan", false, "check the change and show the result; write nothing")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the domain's records are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 3 {
				return cli.Usagef("add takes DOMAIN NAME KIND")
			}
			domain := strings.ToLower(args[0])
			name, err := dnsRecordName(args[1])
			if err != nil {
				return err
			}
			kind, err := dnsRecordKind(args[2])
			if err != nil {
				return err
			}
			if len(vals.values)+len(vals.nodes) != 1 {
				return cli.Usagef("give exactly one --value or --node")
			}
			want, err := vals.slots(kind)
			if err != nil {
				return err
			}
			doc, err := g.readDNSRecords(c, s, domain)
			if err != nil {
				return err
			}
			rec, ok := doc.find(name, kind)
			if !ok {
				return fmt.Errorf("%s has no %s record %s; create it with: sfcli dns records set %s %s %s", domain, kind, name, domain, name, kind)
			}
			for _, old := range rec.Slots {
				if sameSlotValue(old, want[0]) {
					return dnsRecordsUnchanged(c, g, dnsSlotText(want[0])+" is already a value of "+name+" "+kind)
				}
			}
			expected, err := revision.Resolve(func() (uint64, error) { return doc.revision(), nil })
			if err != nil {
				return err
			}
			want[0].ID = dnsSlotID(slotIDs(rec.Slots))
			return g.dnsRecordsChange(c, s, id, planOnly, false, control.DNSSlotAddAction,
				control.DNSRecordsChange{Domain: domain, RecordID: rec.ID, Slot: &want[0]}, expected,
				fmt.Sprintf("Add %s to the %s record %s in %s.", dnsSlotText(want[0]), kind, name, domain), "dns records slot add "+domain+" "+name+" "+kind)
		}),
	}
}

func dnsRecordsSlotRemoveCommand(g *globals) *cli.Command {
	var (
		vals     dnsValueFlags
		planOnly bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "remove",
		Args:  "DOMAIN NAME KIND",
		Short: "Remove one value of a record",
		Long:  "Removes the value given by --value or --node from the record NAME of KIND. The last value cannot be removed: remove the record instead.",
		Flags: func(fs *flag.FlagSet) {
			vals.register(fs)
			fs.BoolVar(&planOnly, "plan", false, "check the change and show the result; write nothing")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the domain's records are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 3 {
				return cli.Usagef("remove takes DOMAIN NAME KIND")
			}
			domain := strings.ToLower(args[0])
			name, err := dnsRecordName(args[1])
			if err != nil {
				return err
			}
			kind, err := dnsRecordKind(args[2])
			if err != nil {
				return err
			}
			if len(vals.values)+len(vals.nodes) != 1 {
				return cli.Usagef("give exactly one --value or --node")
			}
			doc, err := g.readDNSRecords(c, s, domain)
			if err != nil {
				return err
			}
			rec, ok := doc.find(name, kind)
			if !ok {
				return fmt.Errorf("%s has no %s record %s", domain, kind, name)
			}
			var found []dnsrecords.Slot
			for _, sl := range rec.Slots {
				byNode := len(vals.nodes) == 1 && sl.SourceNode != nil && *sl.SourceNode == vals.nodes[0]
				byText := len(vals.values) == 1 && sl.SourceText != nil && sl.Manual && *sl.SourceText == vals.values[0]
				if !byNode && !byText {
					continue
				}
				if vals.priority.set && (sl.Priority == nil || int(*sl.Priority) != vals.priority.v) {
					continue
				}
				found = append(found, sl)
			}
			if len(found) == 0 {
				return fmt.Errorf("the %s record %s in %s has no such value", kind, name, domain)
			}
			if len(found) > 1 {
				var all []string
				for _, sl := range found {
					all = append(all, dnsSlotText(sl))
				}
				return fmt.Errorf("%d values match: %s; add --priority to pick one", len(found), strings.Join(all, ", "))
			}
			slot := &found[0]
			expected, err := revision.Resolve(func() (uint64, error) { return doc.revision(), nil })
			if err != nil {
				return err
			}
			return g.dnsRecordsChange(c, s, id, planOnly, false, control.DNSSlotRemoveAction,
				control.DNSRecordsChange{Domain: domain, RecordID: rec.ID, SlotID: slot.ID}, expected,
				fmt.Sprintf("Remove %s from the %s record %s in %s.", dnsSlotText(*slot), kind, name, domain), "dns records slot remove "+domain+" "+name+" "+kind)
		}),
	}
}

func dnsRecordsClearCommand(g *globals) *cli.Command {
	var (
		yes      bool
		planOnly bool
		id       cli.IDFlag
		revision cli.RevisionFlag
	)
	return &cli.Command{
		Name:  "clear",
		Args:  "DOMAIN",
		Short: "Remove the records a domain left behind",
		Long: `Removes all the records kept for DOMAIN after the domain was removed or
given to another owner (they are shown, never resolved or published, until
cleared). The cluster refuses it while the records still belong to the
domain: use remove for those. It asks for the domain's name typed again;
--yes answers that.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&yes, "yes", false, "do not ask for the domain's name")
			fs.BoolVar(&planOnly, "plan", false, "check the change and show the result; write nothing")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the domain's records are still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("clear takes one DOMAIN")
			}
			domain := strings.ToLower(args[0])
			ctx, cancel := g.Deadline(c)
			v, err := s.Client.DNSRecords(ctx, s.Target, s.Stored.Session, control.DNSRecordsQuery{Domain: domain})
			cancel()
			if err != nil {
				return err
			}
			doc := dnsRecordsDoc{view: v}
			if v.Doc == nil {
				return dnsRecordsUnchanged(c, g, domain+" has no records")
			}
			expected, err := revision.Resolve(func() (uint64, error) { return doc.revision(), nil })
			if err != nil {
				return err
			}
			if !yes && !planOnly {
				if err := g.Prompter(c).ConfirmName(fmt.Sprintf("This removes all %d record(s) of %s.", len(doc.records()), domain), domain); err != nil {
					return err
				}
			}
			return g.dnsRecordsChange(c, s, id, planOnly, true, control.DNSRecordsClearAction,
				control.DNSRecordsChange{Domain: domain}, expected,
				fmt.Sprintf("Remove all %d record(s) of %s.", len(doc.records()), domain), "dns records clear "+domain)
		}),
	}
}
