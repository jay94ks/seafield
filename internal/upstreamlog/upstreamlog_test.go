// SPDX-License-Identifier: Apache-2.0

package upstreamlog

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/storage"
)

func open(t *testing.T, keep time.Duration) (*Store, *storage.DB) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s, err := Open(db, "node-a", keep)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func res(up, result string, n int) enginedns.Result {
	return enginedns.Result{Container: "c1", Upstream: up, Result: result, RTTms: 12, Count: n}
}

func TestStatusTracksFailuresSinceTheLastAnswer(t *testing.T) {
	s, _ := open(t, 7*24*time.Hour)
	now := time.UnixMilli(1_700_000_000_000)
	shop := Source{Tenant: "shop", App: "api"}
	for _, r := range []enginedns.Result{res("1.1.1.1:53", enginedns.OK, 3), res("1.1.1.1:53", enginedns.Timeout, 2), res("1.1.1.1:53", enginedns.ServFail, 1)} {
		if _, err := s.Observe(shop, r, now); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = s.Observe(Source{App: "sfc-web"}, res("9.9.9.9:53", enginedns.NXDomain, 1), now)
	got := s.Status(false, "shop")
	if len(got) != 1 || got[0].Failing != 3 || got[0].Answered != 3 || got[0].Failed != 3 || got[0].LastKind != ServFail || got[0].LastOK == 0 {
		t.Fatalf("tenant status = %+v", got)
	}
	if all := s.Status(true, ""); len(all) != 2 {
		t.Fatalf("cluster status = %+v", all)
	}
	if other := s.Status(false, "blog"); len(other) != 0 {
		t.Fatalf("another tenant sees %+v", other)
	}
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.OK, 1), now)
	if got := s.Status(false, "shop"); got[0].Failing != 0 {
		t.Fatalf("an answer must reset Failing: %+v", got)
	}
}

func TestFailuresCoalesceAndPage(t *testing.T) {
	s, _ := open(t, 7*24*time.Hour)
	base := time.UnixMilli(1_700_000_000_000)
	shop := Source{Tenant: "shop", App: "api"}
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.Timeout, 2), base)
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.Timeout, 3), base.Add(10*time.Second))
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.Timeout, 1), base.Add(2*time.Minute))
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.Refused, 1), base.Add(3*time.Minute))
	_, _ = s.Observe(Source{Tenant: "blog", App: "web"}, res("1.1.1.1:53", enginedns.Error, 1), base.Add(4*time.Minute))
	now := base.Add(5 * time.Minute)
	p, err := s.Page(Query{Tenant: "shop", Limit: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 2 || p.Next == "" || p.Items[0].Kind != Refused || p.Items[1].Count != 1 || p.Counts[Timeout] != 6 || p.Counts[Refused] != 1 || p.Counts[Network] != 0 {
		t.Fatalf("page 1 = %+v", p)
	}
	p2, err := s.Page(Query{Tenant: "shop", Limit: 2, After: p.Next}, now)
	if err != nil || len(p2.Items) != 1 || p2.Items[0].Count != 5 || p2.Next != "" {
		t.Fatalf("page 2 = %+v, %v", p2, err)
	}
	all, _ := s.Page(Query{AllTenants: true, Kind: Network, Limit: 10}, now)
	if len(all.Items) != 1 || all.Items[0].Tenant != "blog" {
		t.Fatalf("network failures = %+v", all)
	}
	if _, err := s.Page(Query{Limit: 10}, now); err == nil {
		t.Fatal("a query without a tenant or AllTenants must be refused")
	}
}

func TestShorterKeepRemovesOldRecordsAndReopenCounts(t *testing.T) {
	s, db := open(t, 7*24*time.Hour)
	base := time.UnixMilli(1_700_000_000_000)
	shop := Source{Tenant: "shop", App: "api"}
	_, _ = s.Observe(shop, res("1.1.1.1:53", enginedns.Timeout, 1), base)
	_, _ = s.Observe(shop, res("8.8.8.8:53", enginedns.Timeout, 1), base.Add(2*time.Hour))
	now := base.Add(3 * time.Hour)
	if err := s.SetKeep(2*time.Hour, now); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Page(Query{Tenant: "shop", Limit: 10}, now)
	if len(p.Items) != 1 || p.Items[0].Upstream != "8.8.8.8:53" {
		t.Fatalf("after keep 2h = %+v", p)
	}
	again, err := Open(db, "node-a", time.Hour)
	if err != nil || again.count != 1 {
		t.Fatalf("reopen count = %d, %v", again.count, err)
	}
}

func TestMergeKeepsNewestFirstAndSumsCounts(t *testing.T) {
	a := Record{Schema: 1, ID: "a", Node: "node-a", At: 10, LastAt: 10, Count: 1, Upstream: "1.1.1.1:53", Tenant: "shop", Kind: Timeout}
	b := a
	b.ID, b.Node, b.At, b.LastAt = "b", "node-b", 20, 20
	m := Merge([]Page{{Items: []Record{a}, Counts: map[string]uint64{Timeout: 1}}, {Items: []Record{b}, Counts: map[string]uint64{Timeout: 4}}, {Missing: []string{"node-c"}}}, 1)
	if len(m.Items) != 1 || m.Items[0].ID != "b" || m.Next == "" || m.Counts[Timeout] != 5 || len(m.Missing) != 1 {
		t.Fatalf("merge = %+v", m)
	}
}

func TestObserveReportsOnlyVisibleChanges(t *testing.T) {
	s, _ := open(t, time.Hour)
	now := time.UnixMilli(1_700_000_000_000)
	shop := Source{Tenant: "shop", App: "api"}
	steps := []struct {
		r    enginedns.Result
		at   time.Duration
		want bool
	}{
		{res("1.1.1.1:53", enginedns.OK, 1), 0, true},                     // new row
		{res("1.1.1.1:53", enginedns.OK, 1), time.Second, false},          // same state
		{res("1.1.1.1:53", enginedns.Timeout, 1), 2 * time.Second, true},  // starts failing, new record
		{res("1.1.1.1:53", enginedns.Timeout, 1), 3 * time.Second, false}, // same run
		{res("1.1.1.1:53", enginedns.Refused, 1), 4 * time.Second, true},  // another kind
		{res("1.1.1.1:53", enginedns.OK, 1), 5 * time.Second, true},       // recovers
	}
	for i, c := range steps {
		got, err := s.Observe(shop, c.r, now.Add(c.at))
		if err != nil || got != c.want {
			t.Fatalf("step %d: changed = %v, %v; want %v", i, got, err, c.want)
		}
	}
}

// An egress lookup failure names its domain, joins repeats into one
// record, and leaves the upstream status rows alone.
func TestEgressFailuresNameTheDomain(t *testing.T) {
	s, _ := open(t, 7*24*time.Hour)
	now := time.UnixMilli(1_700_000_000_000)
	shop := Source{Tenant: "shop", App: "api"}
	for i := range 3 {
		changed, err := s.ObserveEgress(shop, "1.1.1.1:53", "api.example.com", "SERVFAIL", now.Add(time.Duration(i)*time.Second))
		if err != nil || changed != (i == 0) {
			t.Fatal(i, changed, err)
		}
	}
	if _, err := s.ObserveEgress(shop, "none", "other.example.com", "no upstream resolver", now); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(true, ""); len(st) != 0 {
		t.Fatal("egress failures in the upstream status", st)
	}
	p, err := s.Page(Query{Tenant: "shop", App: "api", Kind: EgressCache, Limit: 10}, now.Add(time.Minute))
	if err != nil || len(p.Items) != 2 || p.Counts[EgressCache] != 4 {
		t.Fatal(p, err)
	}
	for _, r := range p.Items {
		if r.Name == "api.example.com" && (r.Count != 3 || r.Reason != "SERVFAIL") {
			t.Fatal(r)
		}
	}
	if _, err := s.ObserveEgress(shop, "1.1.1.1:53", "", "x", now); err == nil {
		t.Error("an egress failure without a name accepted")
	}
	bad := p.Items[0]
	bad.Kind = Timeout
	if bad.Valid() {
		t.Error("a named engine failure accepted")
	}
}
