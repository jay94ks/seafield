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
		{Tenant: "shop", App: "web", Revision: 7, Body: []byte("name: web\n"), Overlays: ov, LocalBody: []byte("local: 1\n"), DefaultNode: "jay2"},
		{Tenant: "shop", App: "batch", Revision: 2, Down: true, Body: []byte("name: batch\n")},
	})
	if err != nil || len(recs) != 2 || recs[0].OldID != "shop/batch" || recs[1].OldID != "shop/web" || recs[1].OldRevision != 7 || recs[1].HasSecret {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if d := string(recs[0].Data); !strings.Contains(d, `"Down":true`) || !strings.Contains(d, `"Document":"name: batch\n"`) || strings.Contains(d, "Overlays") {
		t.Fatalf("data = %s", d)
	}
	if d := string(recs[1].Data); !strings.Contains(d, `"Path":["services","web","replicas"]`) || !strings.Contains(d, `"LocalDocument":"local: 1\n"`) || !strings.Contains(d, `"DefaultNode":"jay2"`) || strings.Contains(string(recs[0].Data), "DefaultNode") {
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
