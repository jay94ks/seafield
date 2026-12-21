// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// notes: the user's notifications of kind, by title.
func notes(t *testing.T, f *fixture, user, kind string) []string {
	t.Helper()
	ns, _, err := f.store.ListNotifications(user, false, 500)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range ns {
		if n.Kind == kind {
			renderNotice(langKorean, n)
			out = append(out, n.Title)
		}
	}
	return out
}

func adminID(t *testing.T, f *fixture) string {
	t.Helper()
	fakeLogin(t, f, "admin")
	_, out := f.do("GET", "/api/v1/auth/session", nil)
	return out["user"].(map[string]any)["id"].(string)
}

// Incident response is off (the default) and the alerts still go: a node
// down to the system administrators, its apps to the managers of their
// tenant, told once while open and once when it answers again.
func TestOpsAlertsNodeDownReachByScope(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e1", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx) // the first read only marks where reading starts
	clock.Add(1)

	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-d", PairID: "node-a/node-d", Kind: "node-unreachable", Target: "node-a/node-d"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 || got[0] != "노드 연결 끊김: node-d" {
		t.Fatalf("admin: %v", got)
	}
	if code, out := f.do("GET", "/api/v1/ops-alerts", nil); code != 200 || len(out["items"].([]any)) != 1 || out["items"].([]any)[0].(map[string]any)["kind"] != alertNodeDown {
		t.Fatalf("ops-alerts: %d %v", code, out)
	}
	// the same fact again: not told again
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-d", PairID: "node-b/node-d", Kind: "node-unreachable", Target: "node-b/node-d"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 {
		t.Fatalf("told twice: %v", got)
	}
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-a", PairID: "node-a/node-d", Kind: "tunnel-up", Target: "node-a/node-d"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 2 || got[0] != "노드 연결 회복: node-d" {
		t.Fatalf("recovered: %v", got)
	}
	if _, out := f.do("GET", "/api/v1/ops-alerts", nil); len(out["items"].([]any)) != 0 {
		t.Fatalf("still open: %v", out)
	}

	// node-b has shop's php-shop: its manager (alice) hears about the
	// app; the viewer (bob) does not; nobody hears of other tenants' apps
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-b", PairID: "node-a/node-b", Kind: "node-unreachable", Target: "node-a/node-b"})
	f.srv.watchOnce(ctx)
	alice := notes(t, f, "u-alice", NotifyOpsAlert)
	if len(alice) == 0 || !strings.Contains(alice[len(alice)-1], "php-shop") || !strings.Contains(alice[len(alice)-1], "node-b") {
		t.Fatalf("alice: %v", alice)
	}
	for _, n := range alice {
		if strings.Contains(n, "ledger") || strings.Contains(n, "payments") {
			t.Fatalf("another tenant's app reached shop: %v", alice)
		}
	}
	if got := notes(t, f, "u-bob", NotifyOpsAlert); len(got) != 0 {
		t.Fatalf("viewer told: %v", got)
	}
}

// Disk low stays open while the filesystem is low, and memory low is its
// own alert.
func TestOpsAlertsResourceLow(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e2", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-b", Kind: "node-resource-low", Target: "node-b:/dev/nvme0n1p1"})
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-c", Kind: "node-resource-low", Target: "node-c"})
	f.srv.watchOnce(ctx)
	got := notes(t, f, admin, NotifyOpsAlert)
	if len(got) != 2 || !slicesHas(got, "디스크 부족(10% 미만): node-b /srv/sfc-ssd (ssd)") || !slicesHas(got, "메모리 부족(90% 이상 사용): node-c") {
		t.Fatalf("admin: %v", got)
	}
	a, err := f.store.GetOpsAlert(alertDiskLow + "|node-b|/dev/nvme0n1p1")
	if err != nil || !a.Open() || a.Scope != alertScopeCluster {
		t.Fatalf("disk alert: %+v %v", a, err)
	}
	if got := notes(t, f, "u-alice", NotifyOpsAlert); len(got) != 0 {
		t.Fatalf("tenants hear of node resources: %v", got)
	}
}

func slicesHas(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Without an automation account the watcher cannot read events: after
// five minutes an alerts-blind alert opens (shown on the dashboard band)
// and resolves once the watcher runs again.
func TestOpsAlertsBlind(t *testing.T) {
	f, _, clock := incidentFixture(t)
	admin := adminID(t, f)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	if _, err := f.store.GetOpsAlert(alertBlind); err == nil {
		t.Fatal("blind at once")
	}
	clock.Add(int64(opsAlertBlindAfter / time.Second))
	f.srv.watchOnce(ctx)
	a, err := f.store.GetOpsAlert(alertBlind)
	if err != nil || !a.Open() || a.Detail != "no-automation" {
		t.Fatalf("blind: %+v %v", a, err)
	}
	if _, out := f.do("GET", "/api/v1/ops-alerts", nil); len(out["items"].([]any)) != 1 {
		t.Fatalf("band: %v", out)
	}
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e3", true, true)
	clock.Add(1)
	f.srv.watchOnce(ctx)
	if a, _ := f.store.GetOpsAlert(alertBlind); a.Open() {
		t.Fatalf("still blind: %+v", a)
	}
	// no list learned yet: the logged-in administrator was told; the
	// recovery reaches the admins learned on the running round
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 2 || got[0] != "경보 다시 받음" || got[1] != "경보를 받을 수 없음" {
		t.Fatalf("admin: %v", got)
	}
}

// The alerts point takes notify webhooks only, with the events of the
// alert list.
func TestOpsAlertsWebhookPoint(t *testing.T) {
	l := &store.WebhookLink{Point: "alerts", Events: []string{alertNodeDown, "down"}}
	h := &store.Webhook{Role: "notify"}
	if msg := checkLink(l, h, nil); !strings.Contains(msg, "down is not an event of alerts") {
		t.Fatalf("check: %q", msg)
	}
	l.Events = []string{alertNodeDown, alertDiskLow}
	if msg := checkLink(l, h, nil); msg != "" {
		t.Fatalf("check: %q", msg)
	}
	if msg := checkLink(l, &store.Webhook{Role: "decide"}, nil); msg == "" {
		t.Fatal("decide accepted")
	}
}

// A certificate alert of an app route reaches the system administrators
// and the app's tenant managers as a certificate notice, once.
func TestOpsAlertsCertificate(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e4", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	ev := sfc.FixtureEvent{Time: clock.Load(), Scope: "app", Tenant: "shop", App: "php-shop", Node: "node-a", Kind: "cert-expiring", Target: "node-a/external",
		Ingress: &sfc.IngressEvent{Gateway: "external", RouteID: "r1", Host: "shop.example.com", Value: 6 * 86400}}
	fake.AddEvent(ev)
	f.srv.watchOnce(ctx)
	want := "인증서 만료 6일 이내: shop.example.com"
	for _, u := range []string{admin, "u-alice"} {
		if got := notes(t, f, u, NotifyCertificate); len(got) != 1 || got[0] != want {
			t.Fatalf("%s: %v", u, got)
		}
	}
	if got := notes(t, f, "u-bob", NotifyCertificate); len(got) != 0 {
		t.Fatalf("viewer: %v", got)
	}
	clock.Add(1)
	ev.Time = clock.Load()
	fake.AddEvent(ev)
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyCertificate); len(got) != 1 {
		t.Fatalf("told twice: %v", got)
	}
}

// A quorum-degraded event is one node's own view (a node that is starting
// sees no leader): not told while sfcd's consensus has a leader and a
// quorum; told when it does not, and resolved once it settles.
func TestOpsAlertsQuorumOneNodeView(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e5", true, true)
	// the fixture's voters answered at its own time
	fake.SetClock(func() time.Time { return time.Unix(1795251600, 0) })
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "cluster", Node: "node-c", Kind: "quorum-degraded", Target: "node-c"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 0 {
		t.Fatalf("told with a leader: %v", got)
	}
	// A status read that fails is unknown, not unhealthy: nothing opens.
	clock.Add(1)
	fake.FailNext("raft-status", sfc.CodeUnavailable)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "cluster", Node: "node-c", Kind: "quorum-degraded", Target: "node-c"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 0 {
		t.Fatalf("a failed read opened the alert: %v", got)
	}
	// The event waited: the next check round reads an unsettled view (the
	// fixture's voters answered long ago) and opens it.
	fake.SetClock(func() time.Time { return time.Unix(1795251600+3600, 0) })
	clock.Add(int64(opsAlertCheckEvery/time.Second) + 1)
	f.srv.watchOnce(ctx)
	fake.SetClock(func() time.Time { return time.Unix(1795251600, 0) })
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 || got[0] != "합의 불안정: 안정된 리더가 없음 (5분 동안 안정되면 자동으로 해제됩니다)" {
		t.Fatalf("not told: %v", got)
	}
	clock.Add(int64(opsAlertQuorumSettled/time.Second) + 1)
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 2 || got[0] != "합의 안정됨" {
		t.Fatalf("not settled: %v", got)
	}
}

// A cluster route (a cluster app's, no tenant) reaches the system
// administrators only.
func TestOpsAlertsCertificateClusterRoute(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e6", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-a", Kind: "cert-expiring", Target: "node-a/external",
		Ingress: &sfc.IngressEvent{Gateway: "external", RouteID: "web", Host: "web.example.com", Value: 5 * 86400}})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyCertificate); len(got) != 1 || got[0] != "인증서 만료 5일 이내: web.example.com" {
		t.Fatalf("admin: %v", got)
	}
	if got := notes(t, f, "u-alice", NotifyCertificate); len(got) != 0 {
		t.Fatalf("tenant told of a cluster route: %v", got)
	}
}

// A round that never ends is blind too.
func TestOpsAlertsStuckRound(t *testing.T) {
	f, _, clock := incidentFixture(t)
	admin := adminID(t, f)
	f.srv.watch.running.Store(true)
	f.srv.watch.started = f.srv.now()
	clock.Add(int64(opsAlertBlindAfter/time.Second) + 1)
	f.srv.incidentTick(t.Context())
	a, err := f.store.GetOpsAlert(alertBlind)
	if err != nil || !a.Open() || a.Detail != "stuck" {
		t.Fatalf("stuck: %+v %v", a, err)
	}
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 || got[0] != "경보를 받을 수 없음" {
		t.Fatalf("admin: %v", got)
	}
}

// A cursor that expired is read again from what sfcd keeps; the alerts
// still take the events after the last read (lab 2026-11-30: a reset lost
// the certificate alert and kept the watcher blind).
func TestOpsAlertsAfterCursorReset(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e7", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.TrimEvents(fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-a", Kind: "tunnel-up", Target: "node-a/node-b", PairID: "node-a/node-b"}))
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-c", Kind: "node-unreachable", PairID: "node-a/node-c", Target: "node-a/node-c"})
	clock.Add(1)
	f.srv.watchOnce(ctx) // cursor expired: reset
	clock.Add(30)
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 || got[0] != "노드 연결 끊김: node-c" {
		t.Fatalf("lost over the reset: %v", got)
	}
	st, _ := f.store.GetIncidentWatcher()
	if st.State != "stopped" {
		t.Fatalf("watcher: %+v", st)
	}
}

// A page that passed a source gap says so: GET /events gives gap, and the
// watcher keeps when (events may be missing; the cursor still holds).
func TestEventsGap(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e8", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-b", Kind: "event-source-gap", Target: "node-b"})
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-c", Kind: "node-unreachable", PairID: "node-a/node-c", Target: "node-a/node-c"})
	f.srv.watchOnce(ctx)
	if _, out := f.do("GET", "/api/v1/incidents", nil); out["watcher"].(map[string]any)["gapAt"] == nil {
		t.Fatalf("watcher: %v", out["watcher"])
	}
	if _, err := f.store.GetOpsAlert(alertNodeDown + "|node-c"); err != nil {
		t.Fatalf("the events after the gap: %v", err)
	}
	if code, out := f.do("GET", "/api/v1/events?kind=node-unreachable", nil); code != 200 || out["gap"] != true {
		t.Fatalf("events: %d %v", code, out)
	}
}

// Removing the automation account stops the watcher at once: its kept
// session is dropped, so alerts-blind opens after five minutes (lab
// 2026-11-30: it read on with the old session and never went blind).
func TestOpsAlertsBlindAfterAccountRemoved(t *testing.T) {
	f, _, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e9", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	if code, _ := f.do("DELETE", "/api/v1/system/automation", nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	clock.Add(1)
	f.srv.watchOnce(ctx)
	clock.Add(int64(opsAlertBlindAfter / time.Second))
	f.srv.watchOnce(ctx)
	a, err := f.store.GetOpsAlert(alertBlind)
	if err != nil || !a.Open() || a.Detail != "no-automation" {
		t.Fatalf("blind: %+v %v", a, err)
	}
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 || got[0] != "경보를 받을 수 없음" {
		t.Fatalf("admin: %v", got)
	}
}

// sfcd sends no certificate recovery: the store says. A host that a
// later certificate took is told as replaced; a host no certificate is
// linked to any more is closed without a notice.
func TestOpsAlertsCertificateSettles(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000ea", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	for _, host := range []string{"shop.example.com", "gone.example.com"} {
		fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "app", Tenant: "shop", App: "php-shop", Node: "node-a", Kind: "cert-expiring", Target: "node-a/external",
			Ingress: &sfc.IngressEvent{Gateway: "external", RouteID: "r-" + host, Host: host, Value: 3 * 86400}})
	}
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyCertificate); len(got) != 2 {
		t.Fatalf("opened: %v", got)
	}
	clock.Add(int64(opsAlertCheckEvery/time.Second) + 1)
	f.srv.watchOnce(ctx)
	got := notes(t, f, admin, NotifyCertificate)
	if len(got) != 3 || got[0] != "인증서 교체됨: shop.example.com" {
		t.Fatalf("settled: %v", got)
	}
	if _, out := f.do("GET", "/api/v1/ops-alerts", nil); len(out["items"].([]any)) != 0 {
		t.Fatalf("still open: %v", out)
	}
}

// A follower counts only itself and the leader as responding: a fresh
// contact with the leader is a settled cluster.
func TestRaftSettledFollowerView(t *testing.T) {
	// A follower counts only itself and the leader; sfcd's QuorumHeld
	// decides (lab 2026-11-30).
	st := sfc.RaftStatus{Leader: "jay3", ObservedBy: "jay2", Quorum: 3, Voters: 4, RespondingVoters: 2, QuorumHeld: true}
	if !raftSettled(st) {
		t.Fatal("follower with leader contact")
	}
	st.QuorumHeld, st.Stale = false, true
	if raftSettled(st) {
		t.Fatal("no majority")
	}
	st.QuorumHeld, st.Leader = true, ""
	if raftSettled(st) {
		t.Fatal("no leader")
	}
}

// A node-down alert of a node that is no longer a member closes on the
// next check without a recovery notice (qa4: a retired node kept the
// dashboard banner).
func TestOpsAlertsNodeDownClosesForARemovedNode(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e9", true, true)
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-gone", PairID: "node-a/node-gone", Kind: "node-unreachable", Target: "node-a/node-gone"})
	f.srv.watchOnce(ctx)
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 {
		t.Fatalf("opened: %v", got)
	}
	ws, err := f.srv.watchSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.alerts.checked = time.Time{}
	f.srv.opsAlertCheck(ctx, ws)
	if a, err := f.store.GetOpsAlert(alertNodeDown + "|node-gone"); err != nil || a.Open() {
		t.Fatalf("still open: %+v %v", a, err)
	}
	if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 1 {
		t.Fatalf("a recovery was told: %v", got)
	}
	// a member that still does not answer keeps its alert
	clock.Add(1)
	fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "node", Node: "node-d", PairID: "node-a/node-d", Kind: "node-unreachable", Target: "node-a/node-d"})
	f.srv.watchOnce(ctx)
	f.srv.alerts.checked = time.Time{}
	f.srv.opsAlertCheck(ctx, ws)
	if a, err := f.store.GetOpsAlert(alertNodeDown + "|node-d"); err != nil || !a.Open() {
		t.Fatalf("node-d closed: %+v %v", a, err)
	}
}

// An event that waited and then finds a settled view is dropped; one older than
// the quiet time is dropped without a read.
func TestOpsAlertsPendingQuorumIsDroppedWhenSettledOrOld(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	admin := adminID(t, f)
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e7", true, true)
	fake.SetClock(func() time.Time { return time.Unix(1795251600, 0) })
	ctx := t.Context()
	f.srv.watchOnce(ctx)
	for _, wait := range []int64{int64(opsAlertCheckEvery/time.Second) + 1, int64(opsAlertQuorumQuiet/time.Second) + 1} {
		clock.Add(1)
		fake.FailNext("raft-status", sfc.CodeUnavailable)
		fake.AddEvent(sfc.FixtureEvent{Time: clock.Load(), Scope: "cluster", Node: "node-c", Kind: "quorum-degraded", Target: "node-c"})
		f.srv.watchOnce(ctx)
		clock.Add(wait)
		if wait > int64(opsAlertQuorumQuiet/time.Second) {
			fake.SetClock(func() time.Time { return time.Unix(1795251600+7200, 0) }) // unhealthy, but too old
		}
		f.srv.watchOnce(ctx)
		if got := notes(t, f, admin, NotifyOpsAlert); len(got) != 0 {
			t.Fatalf("wait %d: opened: %v", wait, got)
		}
	}
}
