// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// importedFixture is a delivery whose running and candidate inputs carry one
// imported field that has no anchor yet.
func importedFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	f := newOverrideFixture(t)
	f.d.d.OverrideRevision = 1
	f.d.d.Imported = []AppFieldOverlay{{Path: appModeOverridePath(), Value: json.RawMessage(`"debug"`), Revision: 1, Actor: "alice"}}
	f.receive(append([]byte("# next\n"), f.body...))
	return f
}

func TestImportedFieldsApplyUntilAnchored(t *testing.T) {
	f := importedFixture(t)
	if f.d.d.Candidate.Plan.Input.Services["web"].Environment["APP_MODE"] != "debug" || len(f.d.d.Candidate.Imported) != 1 {
		t.Fatal("the candidate does not apply the imported field")
	}
	status, err := f.d.Status(f.f.c, f.ctx, f.now)
	if err != nil || len(status.OverridePaths) != 1 || len(status.UnanchoredPaths) != 1 {
		t.Fatal("listing", status, err)
	}
	raw, err := f.d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeDelivery(raw)
	if err != nil || len(again.Imported()) != 1 {
		t.Fatal("snapshot", err)
	}

	// Never both anchored and not.
	both, _ := f.d.clone()
	both.d.Overrides = []DeliveryOverride{{Path: appModeOverridePath(), Value: json.RawMessage(`"x"`), Revision: 1, Actor: "alice", CatalogRevision: 1, Anchors: []DeliveryOverrideAnchor{{Object: f.currentTaskRefs("web")[0], Node: "node-a", Owner: [32]byte{1}}}}}
	if both.validate() == nil {
		t.Fatal("a field held twice validated")
	}

	// A user's newer value replaces it, and a removal removes it.
	if _, err := f.d.PutOverride(f.d.Revision(), 0, f.f.c, f.ctx, "alice", appModeOverridePath(), goal("newer"), f.currentTaskRefs("web")); err == nil {
		t.Fatal("the imported revision was ignored")
	}
	put, err := f.d.PutOverride(f.d.Revision(), 1, f.f.c, f.ctx, "alice", appModeOverridePath(), goal("newer"), f.currentTaskRefs("web"))
	if err != nil || len(put.Imported()) != 0 || len(put.Overrides()) != 1 || put.d.Candidate.Plan.Input.Services["web"].Environment["APP_MODE"] != "newer" {
		t.Fatal("put over an imported field", err)
	}
	released, err := f.d.ReleaseOverride(f.d.Revision(), 1, f.f.c, f.ctx, "alice", appModeOverridePath())
	if err != nil || len(released.Imported()) != 0 || released.d.Candidate.Plan.Input.Services["web"].Environment["APP_MODE"] == "debug" {
		t.Fatal("release of an imported field", err)
	}
}

func TestImportedFieldsAnchorOnlyFromTheDeployThatAppliedThem(t *testing.T) {
	f := importedFixture(t)
	e, ok := f.d.Inventory().Execution()
	if !ok || e.Status() != "Succeeded" {
		t.Fatal("fixture execution", ok)
	}
	// The running selection did not apply it (a queued candidate did).

	f.d.d.Running.Candidate.Imported = nil
	f.d.anchorImported(e)
	if len(f.d.d.Imported) != 1 || len(f.d.d.Overrides) != 0 {
		t.Fatal("anchored from a deploy without the field")
	}
	f.d.d.Running.Candidate.Imported = ownOverlays(f.d.d.Imported)
	f.d.anchorImported(e)
	ref := f.currentTaskRefs("web")[0]
	if len(f.d.d.Imported) != 0 || len(f.d.d.Overrides) != 1 || f.d.d.Overrides[0].Anchors[0].Object != ref || !bytes.Equal(f.d.d.Overrides[0].Value, []byte(`"debug"`)) {
		t.Fatalf("not anchored: %+v", f.d.d.Overrides)
	}
}

func TestImportedFieldWithoutItsServiceIsRefusedByName(t *testing.T) {
	input, err := ParseApp([]byte("name: a\nservices:\n  api:\n    image: docker.io/library/php:8\n"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = applyFieldLayers(input, nil, []AppFieldOverlay{{Path: appModeOverridePath(), Value: json.RawMessage(`"debug"`), Revision: 1, Actor: "alice"}})
	if err == nil || !strings.Contains(err.Error(), "services/web/environment/APP_MODE") {
		t.Fatal("refusal does not name the field", err)
	}
}

// Releasing a field needs Deploy where the field runs, anchored or not.
func TestImportedFieldReleaseNeedsDeployOnItsNodes(t *testing.T) {
	f := importedFixture(t)
	put, err := f.d.PutOverride(f.d.Revision(), 1, f.f.c, f.ctx, "alice", appModeOverridePath(), goal("newer"), f.currentTaskRefs("web"))
	if err != nil {
		t.Fatal(err)
	}
	node := put.Overrides()[0].Anchors[0].Node
	tenant, _ := f.f.c.Tenant("tenant")
	c, err := f.f.c.ChangeNodes("admin", "tenant", tenant.Revision, nil, []string{node})
	if err != nil {
		t.Fatal(err)
	}
	path := appModeOverridePath()
	// The unanchored field asks for the same permission as the anchored one.
	for name, held := range map[string]DeliveryOverride{"unanchored": {Path: path, Anchors: f.d.importedNodes(path)}, "anchored": put.Overrides()[0]} {
		if !f.d.overridePermission(f.f.c, "alice", held, false) || f.d.overridePermission(c, "alice", held, false) {
			t.Fatal("permission does not follow the node:", name)
		}
	}
	for name, d := range map[string]Delivery{"unanchored": f.d, "anchored": put} {
		revision := uint64(1)
		if name == "anchored" {
			revision = put.Overrides()[0].Revision
		}
		if _, err := d.ReleaseOverride(d.Revision(), revision, c, f.ctx, "alice", path); err == nil {
			t.Fatal("released without Deploy on the node:", name)
		}
	}
}
