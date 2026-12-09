// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A trust path prefix (REGISTRY/PREFIX/**) is the 0.1.0 baseline: the entry
// names no feature, and the rule matches whole segments.
func TestTrustPrefixRules(t *testing.T) {
	f := newNodeStorageFixture(t)
	s := f.sessions["admin"]
	s.Scopes = []access.Scope{{Tenant: "*", Actions: append(append([]access.Action(nil), s.Scopes[0].Actions...), access.ManageTrust)}}
	s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
	f.sessions["admin"] = s
	prefix := access.TrustRule{Registry: "reg.vt.lab.test:5443", Repository: "vt/**"}
	exact := access.TrustRule{Registry: "reg.vt.lab.test:5443", Repository: "vt/tagt"}
	add := func(rules ...access.TrustRule) TrustChange { return TrustChange{Tenant: "tenant", Add: rules} }
	used, err := commandFeatures(UserOperation{Change: Change{Action: "set-trust", Payload: mustJSON(t, add(prefix))}})
	if err != nil || len(used.List()) != 0 {
		t.Fatal("a prefix entry names no feature", used, err)
	}
	if used, err = commandFeatures(UserOperation{Change: Change{Action: "set-trust", Payload: mustJSON(t, add(exact))}}); err != nil || len(used.List()) != 0 {
		t.Fatal("an exact rule names no feature", used, err)
	}
	revision := func() uint64 {
		c, _ := f.p.Catalog(f.s)
		v, _ := c.Tenant("tenant")
		return v.Revision
	}
	f.apply("admin", "set-trust", revision(), add(exact), state.Applied)
	f.apply("admin", "set-trust", revision(), add(prefix), state.Applied)
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("tenant")
	if !slices.Contains(v.ImageSources, prefix) {
		t.Fatal("prefix rule stored", v.ImageSources)
	}
	// The stored catalog with a prefix rule reads back.
	if _, err = f.p.Catalog(f.s); err != nil {
		t.Fatal(err)
	}
	if c.CheckImageRepositoryTrust("tenant", "reg.vt.lab.test:5443", "vt/a/b") != nil || c.CheckImageRepositoryTrust("tenant", "reg.vt.lab.test:5443", "vtx/a") == nil {
		t.Fatal("prefix matches whole segments")
	}
	f.apply("admin", "set-trust", revision(), TrustChange{Tenant: "tenant", Remove: []access.TrustRule{prefix}}, state.Applied)
}
