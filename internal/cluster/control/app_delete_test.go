// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func requireBlocker(t *testing.T, view AppDeleteView, want string) {
	t.Helper()
	for _, b := range view.Blockers {
		if strings.Contains(b, want) {
			return
		}
	}
	t.Fatalf("no blocker mentions %q: %q", want, view.Blockers)
}

// A down app with nothing open is deleted; its neighbour and the name stay
// usable, and the checkpoint decodes without the entry.
func TestAppDeleteRemovesOnlyTheDownApp(t *testing.T) {
	p, s, a, _ := appHistoryFixture(t)
	other := a.entries[appKey("tenant", "app")]
	view, found := a.appDeleteView(Volumes{}, "tenant", "app")
	if !found || len(view.Blockers) != 0 || view.Revision != other.Inventory.Revision() {
		t.Fatal("a down app with nothing open is blocked:", view)
	}
	if len(view.Removes) == 0 || len(view.Keeps) == 0 {
		t.Fatal("the view does not say what goes and what stays")
	}
	next, _, deleted := a.deleteApp(Volumes{}, AppDelete{Tenant: "tenant", App: "app"})
	if !deleted {
		t.Fatal("not deleted")
	}
	if _, exists := next.entries[appKey("tenant", "app")]; exists {
		t.Fatal("the entry survived")
	}
	if _, exists := a.entries[appKey("tenant", "app")]; !exists {
		t.Fatal("the original book was mutated")
	}
	// Another entry (kept in memory only: a stored row is keyed by its own
	// scope) is not touched by the delete.
	a.entries[appKey("tenant", "keep")] = other
	both, _, deleted := a.deleteApp(Volumes{}, AppDelete{Tenant: "tenant", App: "app"})
	if _, exists := both.entries[appKey("tenant", "keep")]; !deleted || !exists || len(both.entries) != 1 {
		t.Fatal("another app went with it")
	}
	delete(a.entries, appKey("tenant", "keep"))
	writes, code := p.appsCheckpoint(s, next)
	if code != state.Applied {
		t.Fatal("checkpoint without the entry:", code)
	}
	var result state.Result
	var err error
	s, result, err = state.ApplyReduced(s, s.Index()+1, state.Command{Kind: state.Module, Actor: "legacy-admin", Epoch: 1, RequestID: "after-delete", Key: AppsKey, Expected: s.Object(AppsKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	read, err := p.Apps(s)
	if err != nil {
		t.Fatal("the book without the entry is unreadable:", err)
	}
	if _, exists := read.entries[appKey("tenant", "app")]; exists {
		t.Fatal("the entry came back")
	}
	if _, found := read.appDeleteView(Volumes{}, "tenant", "app"); found {
		t.Fatal("a deleted app is still found (the name is not free)")
	}
}

// Every blocker names what blocks and the command that clears it, and a
// refused delete changes nothing.
func TestAppDeleteRefusalNamesBlockerAndCommand(t *testing.T) {
	_, _, a, _ := appHistoryFixture(t)
	entry := a.entries[appKey("tenant", "app")]
	up := entry
	up.Down = nil
	a.entries[appKey("tenant", "up")] = up
	view, _ := a.appDeleteView(Volumes{}, "tenant", "up")
	requireBlocker(t, view, "not down: sfcli app down up")
	if _, _, deleted := a.deleteApp(Volumes{}, AppDelete{Tenant: "tenant", App: "up"}); deleted {
		t.Fatal("an app that is not down was deleted")
	}
	a.uploads = append(a.uploads, deployment.Upload{Tenant: "tenant", App: "app", ID: "u1"})
	view, _ = a.appDeleteView(Volumes{}, "tenant", "app")
	requireBlocker(t, view, "upload u1 is open")
	next, _, deleted := a.deleteApp(Volumes{}, AppDelete{Tenant: "tenant", App: "app"})
	if deleted || len(next.entries) != len(a.entries) {
		t.Fatal("a refused delete changed the book")
	}
	if _, found := a.appDeleteView(Volumes{}, "tenant", "nobody"); found {
		t.Fatal("an unknown app was found")
	}
	if got := appDeleteRefusal(view); !strings.Contains(got, "sfcli op show u1") {
		t.Fatal("the refusal drops the command:", got)
	}
}

// An app's own volume blocks the delete and is listed for --with-volumes;
// another app's volume (the shared hsim-data case) is never listed.
func TestAppDeleteOwnVolumeBlocksButSharedOneDoesNot(t *testing.T) {
	_, _, a, _ := appHistoryFixture(t)
	f := newBackupCore(t) // volume tenant/app/data
	view, _ := a.appDeleteView(f.view(), "tenant", "app")
	requireBlocker(t, view, "volume data of the app")
	requireBlocker(t, view, "sfcli volume delete app/data")
	if len(view.Volumes) != 1 || view.Volumes[0] != "data" {
		t.Fatal("own volume not listed:", view.Volumes)
	}
	if _, _, deleted := a.deleteApp(f.view(), AppDelete{Tenant: "tenant", App: "app"}); deleted {
		t.Fatal("an app that owns a volume was deleted")
	}
	// The same volume is another app's: the down app only names it.
	entry := a.entries[appKey("tenant", "app")]
	a.entries[appKey("tenant", "other")] = entry
	view, _ = a.appDeleteView(f.view(), "tenant", "other")
	if len(view.Volumes) != 0 || len(view.Blockers) != 0 {
		t.Fatal("a volume of another app blocks or is listed:", view)
	}
}

func TestAppDeleteIsNotBaselineAndNamesItsFeature(t *testing.T) {
	op := UserOperation{Change: Change{Action: "delete-app"}}
	f, err := commandFeatures(op)
	if err != nil || f.Empty() {
		t.Fatal("delete-app names no feature:", err)
	}
}

// The action goes through the real reducer: a running app is refused and the
// refusal writes no app change; an unknown app is refused too.
func TestDeleteAppActionRefusesARunningApp(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	f.features = true
	managedDNSTaskCoreBegin(t, f, "live", "10.80.1.30", "live")
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	before := f.s.Object(AppsKey).Revision
	entry := a.entries[appKey("tenant", "live")]
	f.apply("delete-live", "delete-app", entry.Inventory.Revision(), AppDelete{Tenant: "tenant", App: "live"}, state.NotMet)
	f.apply("delete-nobody", "delete-app", 1, AppDelete{Tenant: "tenant", App: "nobody"}, state.NotMet)
	if f.s.Object(AppsKey).Revision != before {
		t.Fatal("a refused delete wrote the apps book")
	}
}

// A retained namespace goes with the record and a retained volume is judged
// by the volume book; any other retained kind has no removal path and blocks.
func TestAppDeleteRetainedClaims(t *testing.T) {
	retained := func(kind string) deployment.Claim {
		return deployment.Claim{Step: deployment.Step{Kind: kind, Key: "workload/vault/tenant/app/root"}, Retained: true}
	}
	for _, kind := range []string{"namespace", "volume"} {
		if got := claimDeleteBlocker("app", retained(kind)); got != "" {
			t.Fatal("a retained", kind, "blocks:", got)
		}
	}
	if got := claimDeleteBlocker("app", retained("task")); !strings.Contains(got, "retained task") {
		t.Fatal("a retained claim with no removal path does not block:", got)
	}
	closed := retained("task")
	closed.Removed = true
	if got := claimDeleteBlocker("app", closed); got != "" {
		t.Fatal("a removed claim blocks:", got)
	}
	if got := claimDeleteBlocker("app", deployment.Claim{Step: deployment.Step{Kind: "task", Key: "t"}}); !strings.Contains(got, "sfcli app show app") {
		t.Fatal("an open claim names no command:", got)
	}
	_, _, a, _ := appHistoryFixture(t)
	if keys := a.appDeleteNamespaces("tenant", "app"); len(keys) != 0 {
		t.Fatal("a namespace claim from nowhere:", keys)
	}
}
