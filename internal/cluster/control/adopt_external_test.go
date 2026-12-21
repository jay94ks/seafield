// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/images"
)

func externalAdoption(t *testing.T, spec images.Source, oldID string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(ExternalRegistryAdoptionData{Type: "external", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "registries", OldID: oldID, OldRevision: 5, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-external-registry registers an external source from an export with the
// signed adopt operation as its definition; the source then serves image
// lookups like a put one, survives a snapshot round trip, and an ordinary put
// later edits it.
func TestAdoptExternalRegistry(t *testing.T) {
	f, _ := registryFixture(t)
	spec := images.Source{Tenant: "tenant", ID: "ghcr", Authority: "ghcr.io", Repository: "team/**", Enabled: true, Auth: "none"}
	a := externalAdoption(t, spec, "external/tenant/ghcr")
	refuse := func(name string, a exportbundle.Adoption, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptExternalRegistryAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
	}
	ghost := spec
	ghost.Tenant = "ghost"
	// A tenant that is not adopted never reaches the reducer: the operation's
	// own authority check says no.
	if _, r := f.try("admin", AdoptExternalRegistryAction, 0, externalAdoption(t, ghost, "external/ghost/ghcr")); r.Code == state.Applied {
		t.Fatal("a source of a tenant that is not adopted applied")
	}
	wrong := externalAdoption(t, spec, "external/tenant/other")
	if _, r := f.try("admin", AdoptExternalRegistryAction, 0, wrong); r.Code == state.Applied {
		t.Fatal("an old ID that does not name the source applied")
	}
	forged := a
	forged.Digest = strings.Repeat("0", 64)
	refuse("a wrong digest", forged, "digest")

	f.apply("admin", AdoptExternalRegistryAction, 0, a, state.Applied)
	entries, err := f.p.ExternalRegistries(f.s)
	if err != nil || len(entries) != 1 || entries[0].Adopted == nil || entries[0].Adopted.OldRevision != 5 || entries[0].Revision != 1 || entries[0].Reader != nil {
		t.Fatalf("the adopted source: %+v %v", entries, err)
	}
	refuse("the same export again", a, "already adopted")
	changed := spec
	changed.Enabled = false
	other := externalAdoption(t, changed, "external/tenant/ghcr")
	refuse("another export of the same source", other, "already exists")
	items, err := f.p.Adopted(f.s, "registries")
	if err != nil || len(items) != 1 || items["external/tenant/ghcr"] != (AdoptedItem{Digest: a.Digest, NewID: "tenant/ghcr"}) {
		t.Fatalf("adopted registries: %v %v", items, err)
	}

	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.ExternalRegistries(f.s); err != nil {
		t.Fatalf("the adopted source does not load: %v", err)
	}
	// An ordinary put edits it afterwards; the adoption record stays, so the
	// same export again is still answered as already adopted.
	next := spec
	next.Enabled = false
	f.apply("manager", "put-external-registry", 1, ExternalRegistryPut{next}, state.Applied)
	if entries, err = f.p.ExternalRegistries(f.s); err != nil || entries[0].Revision != 2 {
		t.Fatalf("after put: %+v %v", entries, err)
	}
	refuse("the same export after an edit", a, "already adopted")
}
