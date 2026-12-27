// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

func TestAppsCarryTheDocumentAndItsOverlays(t *testing.T) {
	ov := []deployment.AppFieldOverlay{{Path: []string{"services", "web", "replicas"}, Value: []byte(`3`), Revision: 2, Actor: "u1"}}
	recs, notes, err := Apps([]AppFact{
		{Tenant: "shop", App: "web", Revision: 7, Body: []byte("name: web\n"), Overlays: ov, LocalBody: []byte("local: 1\n"), DefaultNode: "jay2", Deployment: "old-id", CD: &AppCD{Paused: true, Approvers: []string{"alice"}}},
		{Tenant: "shop", App: "batch", Revision: 2, Down: true, Body: []byte("name: batch\n")},
	})
	if err != nil || len(recs) != 2 || recs[0].OldID != "shop/batch" || recs[1].OldID != "shop/web" || recs[1].OldRevision != 7 || recs[1].HasSecret {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if d := string(recs[0].Data); !strings.Contains(d, `"Down":true`) || !strings.Contains(d, `"Document":"name: batch\n"`) || strings.Contains(d, "Overlays") {
		t.Fatalf("data = %s", d)
	}
	if d := string(recs[1].Data); !strings.Contains(d, `"Path":["services","web","replicas"]`) || !strings.Contains(d, `"LocalDocument":"local: 1\n"`) || !strings.Contains(d, `"DefaultNode":"jay2"`) || !strings.Contains(d, `"Deployment":"old-id"`) || !strings.Contains(d, `"Paused":true,"Approvers":["alice"]`) || strings.Contains(string(recs[0].Data), "DefaultNode") {
		t.Fatalf("data = %s", d)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "shop/web") || !strings.Contains(notes[0], "1 overlay") {
		t.Fatalf("notes = %v", notes)
	}
}

func TestAppsDropStandaloneAndNameEveryRefusal(t *testing.T) {
	recs, notes, err := Apps([]AppFact{
		{Tenant: "t", App: "c", Standalone: true},
		{Tenant: "t", App: "a"},
		{Tenant: "t", App: "b"},
		{Tenant: "t", App: "ok", Body: []byte("x")},
	})
	if err == nil || !strings.Contains(err.Error(), "t/a") || !strings.Contains(err.Error(), "t/b") {
		t.Fatalf("every refused app must be named: %v", err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "t/c") || !strings.Contains(notes[0], "deployed again") {
		t.Fatalf("notes = %v", notes)
	}
	if len(recs) != 1 || recs[0].OldID != "t/ok" {
		t.Fatalf("recs = %+v", recs)
	}
}

// Settings that are off are named, not carried.
func TestAppsNotesDeliveryThatIsOff(t *testing.T) {
	_, notes, err := Apps([]AppFact{{Tenant: "shop", App: "web", Body: []byte("name: web\n"), CDOff: true}})
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "shop/web") || !strings.Contains(notes[0], "not exported") {
		t.Fatalf("notes %q, %v", notes, err)
	}
}

// A git credential lives in each server's node.yaml: it is named with the apps
// that use it.
func TestAppsNamesGitCredentials(t *testing.T) {
	cd := &AppCD{}
	cd.Policy.Source.Credential = "deploy-key"
	_, notes, err := Apps([]AppFact{{Tenant: "shop", App: "web", Body: []byte("name: web\n"), CD: cd}, {Tenant: "shop", App: "api", Body: []byte("name: api\n"), CD: cd}})
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "shop/deploy-key") || !strings.Contains(notes[0], "shop/api, shop/web") {
		t.Fatalf("notes %q, %v", notes, err)
	}
}

func TestAppsCarryTheRunningImages(t *testing.T) {
	recs, notes, err := Apps([]AppFact{{Tenant: "shop", App: "web", Body: []byte("x"), Images: []deployment.RunningImage{
		{Task: "api/jay1/r1", Ref: "r/api:1", Digest: "r/api@sha256:a"},
		{Task: "api/jay2/r1", Ref: "r/api:1", Digest: "r/api@sha256:a"},
		{Task: "job/jay1/r1", Ref: "r/job:1", Digest: "r/job@sha256:b"},
		{Task: "job/jay2/r1", Ref: "r/job:1", Digest: "r/job@sha256:c"},
		{Task: "web", Ref: "r/web:1"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `"Images":[{"Task":"api","Ref":"r/api:1","Digest":"r/api@sha256:a"},{"Task":"job/jay1/r1","Ref":"r/job:1","Digest":"r/job@sha256:b"},{"Task":"job/jay2/r1","Ref":"r/job:1","Digest":"r/job@sha256:c"}]`
	if d := string(recs[0].Data); !strings.Contains(d, want) {
		t.Fatal(d)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "shop/web") || !strings.Contains(notes[0], "web (r/web:1)") {
		t.Fatal(notes)
	}
}
