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
	data, err := json.Marshal(ExternalRegistryAdoptionData{Type: "external", Source: spec})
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

// The data is read as the 0.1.2.x export writes it.
func TestAdoptExternalRegistryReadsTheExportedShape(t *testing.T) {
	var d ExternalRegistryAdoptionData
	raw := []byte(`{"Type":"external","Source":{"Tenant":"shop","ID":"hub","Authority":"docker.io","Repository":"**","Enabled":true,"Auth":"none"}}`)
	if !strictAdoptData(raw, &d) || d.Source.ID != "hub" {
		t.Fatalf("the exported item is not read: %+v", d)
	}
}

// A later export of an adopted external source replaces it, or removes it when
// the export no longer carries it; one that was changed here, adopted from
// another export, or whose scope changed is refused by name and stays.
func TestAdoptExternalRegistryReplaceAndRemove(t *testing.T) {
	f, _ := registryFixture(t)
	spec := images.Source{Tenant: "tenant", ID: "ghcr", Authority: "ghcr.io", Repository: "team/**", Enabled: true, Auth: "none"}
	first := externalAdoption(t, spec, "external/tenant/ghcr")
	f.apply("admin", AdoptExternalRegistryAction, 0, first, state.Applied)
	later := func(s images.Source) exportbundle.Adoption {
		a := externalAdoption(t, s, "external/tenant/ghcr")
		a.OldRevision, a.Replaces = 9, first.Digest
		a.Digest = exportbundle.AdoptionDigest(a)
		return a
	}
	refuse := func(a exportbundle.Adoption, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptExternalRegistryAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}
	scope := spec
	scope.Authority = "quay.io"
	refuse(later(scope), "cannot change")
	stale := later(spec)
	stale.Replaces = strings.Repeat("a", 64)
	refuse(stale, "another export")

	off := spec
	off.Enabled = false
	f.apply("admin", AdoptExternalRegistryAction, 0, later(off), state.Applied)
	entries, err := f.p.ExternalRegistries(f.s)
	if err != nil || len(entries) != 1 || entries[0].Spec.Enabled || entries[0].Revision != 2 || entries[0].Adopted.Left != 2 || entries[0].Adopted.ExportDigest != later(off).Digest {
		t.Fatalf("after the replacement: %+v %v", entries, err)
	}

	// A person edits it here: the next export does not overwrite or remove it.
	f.apply("manager", "put-external-registry", 2, ExternalRegistryPut{spec}, state.Applied)
	second := later(off)
	changedAgain := off
	changedAgain.Auth = "none"
	changedAgain.Enabled = true
	next := externalAdoption(t, changedAgain, "external/tenant/ghcr")
	next.OldRevision, next.Replaces = 11, second.Digest
	next.Digest = exportbundle.AdoptionDigest(next)
	refuse(next, "changed here")
	gone := exportbundle.Adoption{Kind: "registries", OldID: "external/tenant/ghcr", OldRevision: 11, BundleID: "bundle-1", Replaces: second.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	refuse(gone, "changed here")
	if entries, _ = f.p.ExternalRegistries(f.s); len(entries) != 1 || entries[0].Deleted || !entries[0].Spec.Enabled {
		t.Fatalf("a refused item changed the entry: %+v", entries)
	}
}

// An external source that was not changed here is removed when the later export
// no longer carries it; it is gone from the adopted list.
func TestAdoptExternalRegistryRemoval(t *testing.T) {
	f, _ := registryFixture(t)
	spec := images.Source{Tenant: "tenant", ID: "ghcr", Authority: "ghcr.io", Repository: "team/**", Enabled: true, Auth: "none"}
	first := externalAdoption(t, spec, "external/tenant/ghcr")
	f.apply("admin", AdoptExternalRegistryAction, 0, first, state.Applied)
	gone := exportbundle.Adoption{Kind: "registries", OldID: "external/tenant/ghcr", OldRevision: 11, BundleID: "bundle-1", Replaces: first.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	f.apply("admin", AdoptExternalRegistryAction, 0, gone, state.Applied)
	entries, err := f.p.ExternalRegistries(f.s)
	if err != nil || len(entries) != 1 || !entries[0].Deleted {
		t.Fatalf("after the removal: %+v %v", entries, err)
	}
	if items, err := f.p.Adopted(f.s, "registries"); err != nil || len(items) != 0 {
		t.Fatalf("adopted registries after the removal: %v %v", items, err)
	}
}

// The same definition exported again under another old revision (a bind or
// unbind there moves it) changes nothing but the record of what was adopted:
// the entry keeps its revision and definition.
func TestAdoptExternalRegistrySameDefinitionOnlyMovesTheRecord(t *testing.T) {
	f, _ := registryFixture(t)
	spec := images.Source{Tenant: "tenant", ID: "ghcr", Authority: "ghcr.io", Repository: "team/**", Enabled: true, Auth: "none"}
	first := externalAdoption(t, spec, "external/tenant/ghcr")
	f.apply("admin", AdoptExternalRegistryAction, 0, first, state.Applied)
	before, _ := f.p.ExternalRegistries(f.s)
	again := externalAdoption(t, spec, "external/tenant/ghcr")
	again.OldRevision, again.Replaces = 12, first.Digest
	again.Digest = exportbundle.AdoptionDigest(again)
	f.apply("admin", AdoptExternalRegistryAction, 0, again, state.Applied)
	after, err := f.p.ExternalRegistries(f.s)
	if err != nil || len(after) != 1 || after[0].Revision != before[0].Revision || after[0].Adopted.Left != before[0].Adopted.Left || after[0].Definition.Change.Action != AdoptExternalRegistryAction ||
		after[0].Adopted.ExportDigest != again.Digest || after[0].Adopted.OldRevision != 12 {
		t.Fatalf("after: %+v %v", after, err)
	}
	if a, _ := EntryCommand(after[0].Definition); a != mustEntryCommand(t, before[0].Definition) {
		t.Fatal("the definition moved")
	}
}

func mustEntryCommand(t *testing.T, op UserOperation) state.Command {
	t.Helper()
	c, err := EntryCommand(op)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
