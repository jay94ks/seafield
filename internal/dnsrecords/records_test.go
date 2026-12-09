// SPDX-License-Identifier: Apache-2.0

package dnsrecords

import (
	"net/netip"
	"slices"
	"testing"
)

func text(v string) *string { return &v }

func manual(id, v string) Slot { return Slot{ID: id, Manual: true, SourceText: text(v)} }

func node(id, n string) Slot { return Slot{ID: id, SourceNode: text(n)} }

func TestCheckRules(t *testing.T) {
	prio := uint16(10)
	good := []Record{
		{ID: "a", Name: "@", Kind: KindHostV4, TTL: 300, Slots: []Slot{manual("s1", "203.0.113.1"), node("s2", "vps1")}},
		{ID: "b", Name: "www", Kind: KindHostV6, TTL: 5, Slots: []Slot{manual("s1", "2001:db8::1")}},
		{ID: "c", Name: "*.app", Kind: KindCNAME, TTL: 3600, Slots: []Slot{manual("s1", "web.example.com")}},
		{ID: "d", Name: "_dmarc", Kind: KindTXT, TTL: 300, Slots: []Slot{manual("s1", "v=DMARC1; p=none")}},
		{ID: "e", Name: "@", Kind: KindMX, TTL: 300, Slots: []Slot{{ID: "s1", Manual: true, SourceText: text("mx.example.com"), Priority: &prio}}},
	}
	for _, r := range good {
		if err := Check(r); err != nil {
			t.Fatal(r.ID, err)
		}
	}
	bad := map[string]struct {
		r    Record
		code string
	}{
		"ttl":        {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 4, Slots: []Slot{manual("s", "203.0.113.1")}}, CodeTTLRange},
		"ttl-high":   {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 3601, Slots: []Slot{manual("s", "203.0.113.1")}}, CodeTTLRange},
		"family":     {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 300, Slots: []Slot{manual("s", "2001:db8::1")}}, CodeInvalid},
		"both":       {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 300, Slots: []Slot{{ID: "s", Manual: true, SourceText: text("203.0.113.1"), SourceNode: text("n")}}}, CodeInvalid},
		"neither":    {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 300, Slots: []Slot{{ID: "s"}}}, CodeInvalid},
		"cname-node": {Record{ID: "a", Name: "x", Kind: KindCNAME, TTL: 300, Slots: []Slot{node("s", "n")}}, CodeInvalid},
		"cname-two":  {Record{ID: "a", Name: "x", Kind: KindCNAME, TTL: 300, Slots: []Slot{manual("s", "a.example"), manual("t", "b.example")}}, CodeInvalid},
		"mx-prio":    {Record{ID: "a", Name: "@", Kind: KindMX, TTL: 300, Slots: []Slot{manual("s", "mx.example.com")}}, CodeInvalid},
		"name":       {Record{ID: "a", Name: "A.B", Kind: KindHostV4, TTL: 300, Slots: []Slot{manual("s", "203.0.113.1")}}, CodeInvalid},
		"kind":       {Record{ID: "a", Name: "@", Kind: "srv", TTL: 300, Slots: []Slot{manual("s", "x")}}, CodeInvalid},
		"no-slots":   {Record{ID: "a", Name: "@", Kind: KindHostV4, TTL: 300}, CodeInvalid},
		"txt-long":   {Record{ID: "a", Name: "@", Kind: KindTXT, TTL: 300, Slots: []Slot{manual("s", string(make([]byte, MaxText+1)))}}, CodeInvalid},
	}
	for name, c := range bad {
		if err := Check(c.r); CodeOf(err) != c.code {
			t.Fatal(name, err)
		}
	}
}

func TestApplyDeltas(t *testing.T) {
	var r Records
	add := func(rec Record) Change { return Change{Op: OpRecordAdd, Record: &rec} }
	r, err := Apply(r, add(Record{ID: "web", Name: "@", Kind: KindHostV4, Slots: []Slot{manual("b", "203.0.113.2"), manual("a", "203.0.113.1")}}))
	if err != nil || len(r) != 1 || r[0].TTL != DefaultTTL || r[0].Slots[0].ID != "a" {
		t.Fatal("add", r, err)
	}
	if _, err = Apply(r, add(Record{ID: "web2", Name: "@", Kind: KindHostV4, Slots: []Slot{manual("a", "203.0.113.3")}})); CodeOf(err) != CodeConflict {
		t.Fatal("same name and kind", err)
	}
	if _, err = Apply(r, add(Record{ID: "alias", Name: "@", Kind: KindCNAME, Slots: []Slot{manual("a", "x.example")}})); CodeOf(err) != CodeConflict {
		t.Fatal("cname beside A", err)
	}
	if r, err = Apply(r, Change{Op: OpSlotAdd, ID: "web", Slot: &Slot{ID: "c", SourceNode: text("vps1")}}); err != nil || len(r[0].Slots) != 3 {
		t.Fatal("slot add", err)
	}
	if r, err = Apply(r, Change{Op: OpSlotRemove, ID: "web", SlotID: "b"}); err != nil || len(r[0].Slots) != 2 {
		t.Fatal("slot remove", err)
	}
	if _, err = Apply(r, Change{Op: OpSlotSet, ID: "web", Slot: &Slot{ID: "zz", Manual: true, SourceText: text("203.0.113.9")}}); CodeOf(err) != CodeSlotUnknown {
		t.Fatal("slot set unknown", err)
	}
	set := r[0]
	set.TTL = 60
	if r, err = Apply(r, Change{Op: OpRecordSet, Record: &set}); err != nil || r[0].TTL != 60 {
		t.Fatal("record set", err)
	}
	one, _ := Apply(r, Change{Op: OpSlotRemove, ID: "web", SlotID: "a"})
	if _, err = Apply(one, Change{Op: OpSlotRemove, ID: "web", SlotID: "c"}); CodeOf(err) != CodeInvalid {
		t.Fatal("last slot removed", err)
	}
	if r, err = Apply(r, Change{Op: OpRecordRemove, ID: "web"}); err != nil || len(r) != 0 {
		t.Fatal("record remove", err)
	}
	full := Records{}
	rec := Record{ID: "many", Name: "@", Kind: KindTXT}
	for i := 0; i < MaxSlots; i++ {
		rec.Slots = append(rec.Slots, manual(string(rune('a'+i/26))+string(rune('a'+i%26)), "x"))
	}
	if full, err = Apply(full, add(rec)); err != nil {
		t.Fatal(err)
	}
	if _, err = Apply(full, Change{Op: OpSlotAdd, ID: "many", Slot: &Slot{ID: "zz", Manual: true, SourceText: text("y")}}); CodeOf(err) != CodeFull {
		t.Fatal("33rd slot", err)
	}
	if Stored(full) != nil {
		t.Fatal("stored")
	}
}

// A SourceNode slot follows the node's external addresses: when they
// change, so do the values; a node gone or without an address of the
// family is unresolved, and the record's other slots stay.
func TestResolve(t *testing.T) {
	r := Records{{ID: "web", Name: "@", Kind: KindHostV4, TTL: 300, Slots: []Slot{manual("a", "203.0.113.1"), node("b", "vps1"), node("c", "gone"), node("d", "v6only")}}}
	addrs := map[string][]netip.Addr{
		"vps1":   {netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("2001:db8::7"), netip.MustParseAddr("198.51.100.7")},
		"v6only": {netip.MustParseAddr("2001:db8::8")},
	}
	got := Resolve(r, addrs)
	if !slices.Equal(got["web/a"].Resolved, []string{"203.0.113.1"}) || !slices.Equal(got["web/b"].Resolved, []string{"198.51.100.7"}) || got["web/c"].Unresolved != NodeGone || got["web/d"].Unresolved != NodeNoAddress {
		t.Fatal(got)
	}
	addrs["vps1"] = []netip.Addr{netip.MustParseAddr("198.51.100.9")}
	if got = Resolve(r, addrs); !slices.Equal(got["web/b"].Resolved, []string{"198.51.100.9"}) {
		t.Fatal("address change not followed", got)
	}
}
