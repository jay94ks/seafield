// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// sourcesAdoption is a "sources-off" item as the 0.1.2.x export writes it; no
// data takes the adoption back.
func sourcesAdoption(revision uint64, replaces string, data string) exportbundle.Adoption {
	a := exportbundle.Adoption{Kind: "registries", OldID: "sources-off/tenant", OldRevision: revision, BundleID: "bundle-1", Replaces: replaces}
	if data != "" {
		a.Data = json.RawMessage(data)
	}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func TestAdoptTenantRegistrySourcesAcrossImports(t *testing.T) {
	f, _ := registryFixture(t)
	apply := func(a exportbundle.Adoption) {
		t.Helper()
		f.apply("admin", AdoptTenantRegistrySourcesAction, 0, a, state.Applied)
	}
	refuse := func(a exportbundle.Adoption, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptTenantRegistrySourcesAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}
	off := func(want ...string) {
		t.Helper()
		record, err := f.p.TenantRegistrySources(f.s, "tenant")
		if err != nil || !slices.Equal(record.Disabled, want) {
			t.Fatalf("switched off %v, want %v (%v)", record.Disabled, want, err)
		}
	}

	first := sourcesAdoption(3, "", `{"Type":"sources-off","Tenant":"tenant","Disabled":["builtin/x","external/mirror"]}`)
	apply(first)
	off("builtin/x", "external/mirror")
	refuse(first, "already adopted")
	items, err := f.p.Adopted(f.s, "registries")
	if err != nil || items["sources-off/tenant"] != (AdoptedItem{Digest: first.Digest, NewID: "tenant"}) {
		t.Fatalf("adopted: %v %v", items, err)
	}
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}

	second := sourcesAdoption(4, first.Digest, `{"Type":"sources-off","Tenant":"tenant","Disabled":["external/mirror"]}`)
	apply(second)
	off("external/mirror")

	apply(sourcesAdoption(0, second.Digest, ""))
	off()
	if items, err = f.p.Adopted(f.s, "registries"); err != nil || len(items) != 0 {
		t.Fatalf("after removal: %v %v", items, err)
	}

	// A list changed in this cluster stays.
	third := sourcesAdoption(5, "", `{"Type":"sources-off","Tenant":"tenant","Disabled":["builtin/x","external/mirror"]}`)
	apply(third)
	record, _ := f.p.TenantRegistrySources(f.s, "tenant")
	f.apply("manager", TenantRegistrySourcesAction, record.Revision, TenantRegistrySourcesChange{Tenant: "tenant", Enable: []string{"builtin/x"}}, state.Applied)
	refuse(sourcesAdoption(6, third.Digest, `{"Type":"sources-off","Tenant":"tenant","Disabled":["builtin/x"]}`), "changed in this cluster")
	refuse(sourcesAdoption(0, third.Digest, ""), "changed in this cluster")
	off("external/mirror")
}
