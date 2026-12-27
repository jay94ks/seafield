// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// The list selects what `ingresses` selects, and names no mapping or node to
// an account that may not see it.
func TestIngressListIsAuthorizedPerRow(t *testing.T) {
	f, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	all, err := f.p.IngressList(f.s, f.session, 2, IngressListQuery{}, IngressListMax)
	if err != nil || len(all.Mappings) == 0 || len(all.Nodes) == 0 || all.Next != "" {
		t.Fatal(all.Mappings, err)
	}
	row := all.Mappings[0]
	if after, err := f.p.IngressList(f.s, f.session, 2, IngressListQuery{After: all.Mappings[len(all.Mappings)-1].Key}, IngressListMax); err != nil || len(after.Mappings) != 0 {
		t.Fatal("after the last key", after.Mappings, err)
	}
	owned, err := f.p.IngressRows(f.s, f.session, 2, IngressListQuery{Node: row.Node}, []string{row.Key})
	if err != nil || len(owned.Mappings) != 1 || owned.Mappings[0].Key != row.Key || len(owned.Nodes) != 1 {
		t.Fatal(owned.Mappings, err)
	}

	// The same user with a session limited to another tenant.
	other := f.session
	other.Scopes = []access.Scope{{Tenant: "elsewhere", Actions: []access.Action{access.Read}}}
	other.Signature = ed25519.Sign(f.node, access.SessionBytes(other))
	for _, q := range []IngressListQuery{{}, {Node: row.Node}} {
		got, err := f.p.IngressList(f.s, other, 2, q, IngressListMax)
		if err != nil || len(got.Mappings) != 0 || len(got.Nodes) != 0 || got.Next != "" {
			t.Fatal("another tenant's account sees", q, got.Mappings, got.Nodes, err)
		}
		rows, err := f.p.IngressRows(f.s, other, 2, q, []string{row.Key})
		if err != nil || len(rows.Mappings) != 0 || len(rows.Nodes) != 0 {
			t.Fatal("asking the owner for the key shows", rows.Mappings, rows.Nodes, err)
		}
	}
	if _, err := f.p.IngressList(f.s, other, 2, IngressListQuery{Tenant: row.Tenant}, IngressListMax); !errors.Is(err, access.ErrDenied) {
		t.Fatal("naming the tenant", err)
	}
}
