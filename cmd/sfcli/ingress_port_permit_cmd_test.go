// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestParsePortRange(t *testing.T) {
	for in, want := range map[string][2]uint16{"80": {80, 80}, "8000-8100": {8000, 8100}, "5432-5432": {5432, 5432}, "1-65535": {1, 65535}} {
		lo, hi, err := parsePortRange(in)
		if err != nil || lo != want[0] || hi != want[1] {
			t.Errorf("%q: %d-%d %v", in, lo, hi, err)
		}
	}
	for _, bad := range []string{"", "0", "0-5", "9-8", "x", "1-", "-5", "70000", "1-70000", "1-2-3", " 5"} {
		if _, _, err := parsePortRange(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// An administrator grants a tenant a port range, sees it, is refused an
// overlap with the reason, and revokes it.
func TestIngressPortPermitGrantListRevoke(t *testing.T) {
	n := newCLINode(t, "lab", "shop")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	n.run(0, "-y", "ingress", "port-permit", "grant", "lab", "node", "8000-8100")
	list := n.run(0, "ingress", "port-permit", "ls")
	if !strings.Contains(list, "lab") || !strings.Contains(list, "8000-8100") {
		t.Fatal(list)
	}
	// Another tenant's overlap is refused; the CLI exits non-zero.
	var out, diag bytes.Buffer
	if code := run([]string{"-y", "ingress", "port-permit", "grant", "shop", "node", "8050-8200"}, &out, &diag); code == 0 {
		t.Fatal("an overlapping grant was accepted:", out.String())
	}
	if !strings.Contains(out.String()+diag.String(), "overlaps a grant") {
		t.Fatal("the refusal gives its reason:", out.String(), diag.String())
	}
	if list = n.run(0, "--tenant", "shop", "ingress", "port-permit", "ls"); strings.Contains(list, "8000") {
		t.Fatal("shop sees lab's grant:", list)
	}
	n.run(0, "-y", "ingress", "port-permit", "revoke", "lab", "node", "8000-8100")
	if list = n.run(0, "ingress", "port-permit", "ls"); strings.Contains(list, "8000-8100") {
		t.Fatal(list)
	}
	// A bad range is a usage error (2) before anything is sent.
	n.run(2, "-y", "ingress", "port-permit", "grant", "lab", "node", "9-8")
}
