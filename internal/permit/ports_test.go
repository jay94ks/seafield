// SPDX-License-Identifier: Apache-2.0

package permit

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func grant(t *testing.T, b PortBook, tenant, node string, lo, hi uint16) PortBook {
	t.Helper()
	next, err := b.Grant(PortPermit{Tenant: tenant, Node: node, Lo: lo, Hi: hi}, b.Revision)
	if err != nil {
		t.Fatalf("grant %s %s %d-%d: %v", tenant, node, lo, hi, err)
	}
	return next
}

// A tenant's range on a node never crosses another grant on that node, and
// the refusal says where they cross.
func TestPortGrantsNeverOverlapOnANode(t *testing.T) {
	b := NewPortBook([32]byte{1})
	b = grant(t, b, "lab", "vps-1", 8000, 8100)
	b = grant(t, b, "shop", "vps-1", 9000, 9000)
	b = grant(t, b, "shop", "vps-2", 8000, 8100) // another node: no overlap
	for _, c := range []struct {
		name         string
		tenant       string
		node         string
		lo, hi       uint16
		over         string
		ownTenantToo bool
	}{
		{"inside", "shop", "vps-1", 8050, 8060, "8050-8060", false},
		{"crossing the end", "shop", "vps-1", 8050, 8200, "8050-8100", false},
		{"crossing the start", "shop", "vps-1", 7000, 8000, "8000", false},
		{"covering", "shop", "vps-1", 7000, 9500, "8000-8100", false},
		{"the same tenant again", "lab", "vps-1", 8100, 8200, "8100", true},
	} {
		_, err := b.Grant(PortPermit{Tenant: c.tenant, Node: c.node, Lo: c.lo, Hi: c.hi}, b.Revision)
		var over *OverlapError
		if !errors.As(err, &over) || !errors.Is(err, ErrPortPermit) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !strings.Contains(err.Error(), "(overlap: "+c.over+")") || !strings.Contains(err.Error(), "node vps-1") || !strings.Contains(err.Error(), "tenant lab") && !strings.Contains(err.Error(), "tenant shop") {
			t.Fatalf("%s: reason %q", c.name, err)
		}
	}
	// Touching ranges are fine.
	grant(t, b, "lab", "vps-1", 8101, 8200)
	grant(t, b, "lab", "vps-1", 7000, 7999)
}

func TestPortGrantRevokeAndAllows(t *testing.T) {
	b := grant(t, NewPortBook([32]byte{1}), "lab", "vps-1", 8000, 8100)
	if !b.Allows("lab", "vps-1", 8000) || !b.Allows("lab", "vps-1", 8100) || !b.Allows("lab", "vps-1", 8050) {
		t.Fatal("a port inside the range is not allowed")
	}
	for name, ok := range map[string]bool{
		"below":        b.Allows("lab", "vps-1", 7999),
		"above":        b.Allows("lab", "vps-1", 8101),
		"other tenant": b.Allows("shop", "vps-1", 8050),
		"other node":   b.Allows("lab", "vps-2", 8050),
	} {
		if ok {
			t.Fatal(name, "was allowed")
		}
	}
	if got := b.Checked("lab", "vps-1"); !strings.Contains(got, "8000-8100") {
		t.Fatal(got)
	}
	if got := b.Checked("shop", "vps-1"); !strings.Contains(got, "no port grant") {
		t.Fatal(got)
	}
	if _, err := b.Revoke("lab", "vps-1", 8000, 8099, b.Revision); !errors.Is(err, ErrNoPortPermit) {
		t.Fatalf("revoking a range that is not a grant: %v", err)
	}
	if _, err := b.Revoke("lab", "vps-1", 8000, 8100, b.Revision+1); err == nil {
		t.Fatal("revoke ignored the revision")
	}
	next, err := b.Revoke("lab", "vps-1", 8000, 8100, b.Revision)
	if err != nil || next.Revision != b.Revision+1 || len(next.Permits) != 0 || next.Allows("lab", "vps-1", 8050) {
		t.Fatal("revoke", err)
	}
	// The old range is free for another tenant now.
	grant(t, next, "shop", "vps-1", 8000, 8100)
}

func TestPortBookIsSortedBoundedAndStrict(t *testing.T) {
	b := NewPortBook([32]byte{1})
	b = grant(t, b, "b", "vps-2", 100, 200)
	b = grant(t, b, "a", "vps-1", 300, 400)
	b = grant(t, b, "a", "vps-1", 10, 20)
	var order []string
	for _, p := range b.Permits {
		order = append(order, p.Node+" "+p.String())
	}
	if !slices.Equal(order, []string{"vps-1 10-20", "vps-1 300-400", "vps-2 100-200"}) {
		t.Fatal(order)
	}
	if b.Validate() != nil {
		t.Fatal("a granted book is not valid")
	}
	bad := b
	bad.Permits = slices.Clone(b.Permits)
	bad.Permits[0], bad.Permits[1] = bad.Permits[1], bad.Permits[0]
	if bad.Validate() == nil {
		t.Fatal("an unsorted book is valid")
	}
	overlap := b
	overlap.Permits = append(slices.Clone(b.Permits[:1]), PortPermit{Tenant: "x", Node: "vps-1", Lo: 15, Hi: 30})
	if overlap.Validate() == nil {
		t.Fatal("an overlapping book is valid")
	}
	for _, p := range []PortPermit{{Tenant: "", Node: "n", Lo: 1, Hi: 2}, {Tenant: "t", Node: "n", Lo: 0, Hi: 2}, {Tenant: "t", Node: "n", Lo: 5, Hi: 4}} {
		if _, err := b.Grant(p, b.Revision); err == nil {
			t.Fatalf("grant %+v was accepted", p)
		}
	}
	if _, err := b.Grant(PortPermit{Tenant: "t", Node: "n", Lo: 1, Hi: 2}, b.Revision+1); err == nil {
		t.Fatal("grant ignored the revision")
	}
	full := NewPortBook([32]byte{1})
	for i := 0; i < MaxPortPermits; i++ {
		full.Permits = append(full.Permits, PortPermit{Tenant: "t", Node: "n", Lo: uint16(i + 1), Hi: uint16(i + 1)})
	}
	if full.Validate() != nil {
		t.Fatal("a full book is not valid")
	}
	if _, err := full.Grant(PortPermit{Tenant: "t", Node: "m", Lo: 1, Hi: 1}, 0); !errors.Is(err, ErrPortBookFull) {
		t.Fatalf("a full book took a grant: %v", err)
	}
}
