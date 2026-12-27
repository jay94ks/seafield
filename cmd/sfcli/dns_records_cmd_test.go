// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/dnsrecords"
)

func TestDNSRecordIDsFollowTheWebRule(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		taken      []string
		want       string
	}{
		{"@", "host-v4", nil, "apex-a"},
		{"www", "host-v4", nil, "www-a"},
		{"*.api", "txt", nil, "wildcard-api-txt"},
		{"a_b.c", "cname", nil, "a-b-c-cname"},
		{"www", "host-v4", []string{"www-a"}, "www-a-2"},
		{"www", "host-v4", []string{"www-a", "www-a-2"}, "www-a-3"},
		{strings.Repeat("x", 40), "host-v6", nil, strings.Repeat("x", 27) + "-aaaa"},
	} {
		if got := dnsRecordID(c.name, c.kind, c.taken); got != c.want || len(got) > 32 {
			t.Errorf("%s %s: %q, want %q", c.name, c.kind, got, c.want)
		}
	}
	if dnsSlotID([]string{"s1", "s3"}) != "s2" {
		t.Fatal("first free slot ID")
	}
}

func TestDNSRecordsCommands(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "--tenant", "", "ingress", "domain", "add", "example.com")
	f.run(0, "--tenant", "", "ingress", "domain", "assign", "example.com", "--cluster")

	type listed struct {
		Revision uint64
		Records  []dnsRecordsListRow
	}
	list := func() listed {
		t.Helper()
		var v listed
		f.json(&v, "--tenant", "", "dns", "records", "list", "example.com")
		return v
	}
	run := func(want int, args ...string) string {
		t.Helper()
		return f.run(want, append([]string{"--tenant", ""}, append([]string{"dns", "records"}, args...)...)...)
	}

	if v := list(); len(v.Records) != 0 {
		t.Fatalf("%+v", v)
	}
	run(0, "set", "example.com", "www", "host-v4", "--ttl", "120", "--value", "203.0.113.10")
	v := list()
	if len(v.Records) != 1 || v.Records[0].ID != "www-a" || v.Records[0].TTL != 120 || strings.Join(v.Records[0].Values, ",") != "203.0.113.10" {
		t.Fatalf("%+v", v)
	}

	// The same content again sends nothing: the revision stays.
	before := v.Revision
	if out := run(0, "set", "example.com", "WWW", "host-v4", "--value", "203.0.113.10"); !strings.Contains(out, "unchanged") {
		t.Fatal(out)
	}
	if list().Revision != before {
		t.Fatal("unchanged wrote")
	}

	// --plan checks and writes nothing.
	run(0, "set", "example.com", "www", "host-v4", "--value", "203.0.113.11", "--plan")
	if list().Revision != before {
		t.Fatal("--plan wrote")
	}
	run(1, "set", "example.com", "www", "host-v4", "--value", "not-an-address", "--plan")

	// set replaces the values: afterwards exactly the ones given, the TTL stays.
	run(0, "set", "example.com", "www", "host-v4", "--value", "203.0.113.11", "--value", "203.0.113.12")
	v = list()
	if len(v.Records) != 1 || v.Records[0].TTL != 120 || strings.Join(v.Records[0].Values, ",") != "203.0.113.11,203.0.113.12" {
		t.Fatalf("%+v", v)
	}

	// A stale --if-revision is refused and writes nothing.
	run(1, "set", "example.com", "www", "host-v4", "--value", "203.0.113.20", "--if-revision", "1")
	if got := list(); got.Revision != v.Revision {
		t.Fatalf("stale revision wrote: %+v", got)
	}

	// Values one at a time.
	run(0, "slot", "add", "example.com", "www", "host-v4", "--value", "203.0.113.13")
	if out := run(0, "slot", "add", "example.com", "www", "host-v4", "--value", "203.0.113.13"); !strings.Contains(out, "unchanged") {
		t.Fatal(out)
	}
	run(0, "slot", "remove", "example.com", "www", "host-v4", "--value", "203.0.113.11")
	got := list().Records[0].Values
	slices.Sort(got)
	if strings.Join(got, ",") != "203.0.113.12,203.0.113.13" {
		t.Fatal(got)
	}
	run(1, "slot", "remove", "example.com", "www", "host-v4", "--value", "203.0.113.99")
	run(2, "slot", "add", "example.com", "www", "host-v4")
	run(2, "slot", "add", "example.com", "www", "host-v4", "--value", "1.1.1.1", "--node", "node-a")
	run(1, "slot", "add", "example.com", "nothing", "host-v4", "--value", "1.1.1.1")

	// mx keeps its priority; a priority on another kind is a usage error.
	run(0, "set", "example.com", "@", "mx", "--value", "mail.example.com", "--priority", "20")
	run(2, "set", "example.com", "@", "txt", "--value", "x", "--priority", "20")
	run(2, "set", "example.com", "www", "txt", "--node", "node-a")
	run(2, "set", "example.com", "www", "bogus", "--value", "x")
	run(2, "set", "example.com", "www", "txt")
	// Priority 0 is a value, not "left out": slot remove finds it by 0, and
	// two values that differ only in priority need --priority to pick one.
	run(0, "set", "example.com", "zero", "mx", "--value", "mail.example.com", "--priority", "0")
	run(0, "slot", "add", "example.com", "zero", "mx", "--value", "mail.example.com", "--priority", "5")
	run(1, "slot", "remove", "example.com", "zero", "mx", "--value", "mail.example.com")
	run(0, "slot", "remove", "example.com", "zero", "mx", "--value", "mail.example.com", "--priority", "0")
	run(1, "slot", "remove", "example.com", "zero", "mx", "--value", "mail.example.com", "--priority", "0")
	run(0, "remove", "example.com", "zero", "mx")
	run(2, "set", "example.com", "www", "txt", "--value", "x", "--priority", "0")
	// A TTL outside the cluster's range is refused, not folded into another.
	for _, ttl := range []string{"0", "4", "3601", "4294967596", "-1", "x"} {
		run(2, "set", "example.com", "www", "txt", "--value", "x", "--ttl", ttl)
	}
	var all listed
	f.json(&all, "--tenant", "", "dns", "records", "list", "example.com")
	if len(all.Records) != 2 {
		t.Fatalf("%+v", all)
	}

	// The summary of the domains that have records.
	var sum []struct {
		Domain  string
		Records int
	}
	f.json(&sum, "--tenant", "", "dns", "records", "list")
	if len(sum) != 1 || sum[0].Domain != "example.com" || sum[0].Records != 2 {
		t.Fatalf("%+v", sum)
	}

	run(0, "remove", "example.com", "www", "host-v4")
	run(1, "remove", "example.com", "www", "host-v4")
	if len(list().Records) != 1 {
		t.Fatal("remove")
	}

	// clear is for the records a domain left behind; while the domain still
	// has them the cluster refuses it, and the person types the name or says
	// --yes first.
	run(1, "clear", "example.com")
	run(1, "clear", "example.com", "--yes")
	if len(list().Records) != 1 {
		t.Fatal("clear of live records")
	}
	f.run(0, "--tenant", "", "ingress", "domain", "remove", "example.com")
	var left struct{ Records []dnsRecordsListRow }
	f.json(&left, "--tenant", "", "dns", "records", "list", "example.com")
	run(1, "set", "example.com", "www", "host-v4", "--value", "203.0.113.10")
	run(0, "clear", "example.com", "--yes")
	f.json(&left, "--tenant", "", "dns", "records", "list", "example.com")
	if len(left.Records) != 0 {
		t.Fatalf("%+v", left)
	}
	if out := run(0, "clear", "example.com", "--yes"); !strings.Contains(out, "unchanged") {
		t.Fatal(out)
	}
}

func TestDNSRecordsNameTheNodeValuesASetWouldDrop(t *testing.T) {
	node := "vps-1"
	text := "203.0.113.10"
	cur := dnsrecords.Record{Slots: []dnsrecords.Slot{
		{ID: "s1", SourceNode: &node},
		{ID: "s2", Manual: true, SourceText: &text},
	}}
	if !sameSlotValue(cur.Slots[0], dnsrecords.Slot{SourceNode: &node}) || sameSlotValue(cur.Slots[0], cur.Slots[1]) {
		t.Fatal("slot values compared wrong")
	}
	if got := droppedNodeValues(cur.Slots, map[string]bool{"s2": true}); len(got) != 1 || got[0] != "node vps-1" {
		t.Fatal(got)
	}
	if got := droppedNodeValues(cur.Slots, map[string]bool{"s1": true}); len(got) != 0 {
		t.Fatal(got)
	}
	if dnsSlotText(cur.Slots[0]) != "node vps-1" || dnsSlotText(cur.Slots[1]) != "203.0.113.10" {
		t.Fatal(dnsSlotText(cur.Slots[0]), dnsSlotText(cur.Slots[1]))
	}
}
