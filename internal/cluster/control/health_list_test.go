// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// A cluster manager is told of every active node; another account only of the
// nodes of ingresses it may see, and no drain.
func TestHealthListNodesAreAuthorized(t *testing.T) {
	f, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	all, limited, err := f.p.IngressHealthNodes(f.s, f.session, 2, IngressHealthListQuery{})
	if err != nil || limited || len(all) == 0 {
		t.Fatal(all, limited, err)
	}
	if one, _, err := f.p.IngressHealthNodes(f.s, f.session, 2, IngressHealthListQuery{Node: all[0].Node}); err != nil || len(one) != 1 {
		t.Fatal(one, err)
	}
	if _, err := f.p.NodeDrains(f.s, f.session, 2); err != nil {
		t.Fatal(err)
	}
	as := func(tenant string) access.Session {
		s := f.session
		s.Scopes = []access.Scope{{Tenant: tenant, Actions: []access.Action{access.Read}}}
		s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
		return s
	}
	own, limited, err := f.p.IngressHealthNodes(f.s, as("tenant"), 2, IngressHealthListQuery{})
	if err != nil || !limited || len(own) != 1 {
		t.Fatal("the tenant sees its ingress node only", own, limited, err)
	}
	for _, q := range []IngressHealthListQuery{{}, {Node: all[0].Node}} {
		if other, _, err := f.p.IngressHealthNodes(f.s, as("elsewhere"), 2, q); err != nil || len(other) != 0 {
			t.Fatal("another tenant's account is told", other, err)
		}
	}
	if _, err := f.p.NodeDrains(f.s, as("tenant"), 2); !errors.Is(err, access.ErrDenied) {
		t.Fatal("a tenant account reads drains", err)
	}
}
