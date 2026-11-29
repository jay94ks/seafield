// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/engineevents"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/moby/moby/api/types/events"
)

func TestDNSSourceNamesTenantAppsAndClusterApps(t *testing.T) {
	for _, c := range []struct {
		attrs map[string]string
		want  upstreamlog.Source
		ok    bool
	}{
		{map[string]string{"org.sfc.key": "workload/task/shop/api/web"}, upstreamlog.Source{Tenant: "shop", App: "api"}, true},
		{map[string]string{"org.sfc.key": "workload/task/shop/api/web/node-a/r1"}, upstreamlog.Source{Tenant: "shop", App: "api"}, true},
		{map[string]string{"org.sfc.cluster-app": "sfc-web"}, upstreamlog.Source{App: "sfc-web"}, true},
		{map[string]string{"org.sfc.key": "workload/build/shop/x/y"}, upstreamlog.Source{}, false},
		{map[string]string{}, upstreamlog.Source{}, false},
	} {
		got, ok := dnsSource(c.attrs)
		if got != c.want || ok != c.ok {
			t.Errorf("dnsSource(%v) = %+v, %v", c.attrs, got, ok)
		}
	}
}

func TestUpstreamDNSEventsKeepPlacedResults(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, _ := upstreamlog.Open(db, "node-a", time.Hour)
	r := &Runtime{upstreamLog: store}
	h := r.upstreamDNSEvents()
	ev := func(key, result string) events.Message {
		attrs := enginedns.Result{Upstream: "1.1.1.1:53", Result: result, RTTms: 5, Count: 2}.Attributes()
		attrs["org.sfc.key"] = key
		return events.Message{Type: events.ContainerEventType, Action: enginedns.Action, Actor: events.Actor{ID: "c1", Attributes: attrs}}
	}
	for _, m := range []events.Message{ev("workload/task/shop/api/web", enginedns.Timeout), ev("unknown", enginedns.Timeout)} {
		if !h.Wants(m) {
			t.Fatal("handler must want seafield.dns")
		}
		if err := h.Handle(t.Context(), engineevents.Record{Event: m}); err != nil {
			t.Fatal(err)
		}
	}
	if h.Wants(events.Message{Type: events.ContainerEventType, Action: events.ActionStart}) {
		t.Fatal("handler must not want other events")
	}
	if st := store.Status(true, ""); len(st) != 1 || st[0].Tenant != "shop" || st[0].Failing != 2 {
		t.Fatalf("status = %+v", st)
	}
}

func TestDNSObserveRequestsAreBounded(t *testing.T) {
	q := upstreamlog.Query{Tenant: "shop", Limit: 10}
	for _, c := range []struct {
		q  dnsObserve
		ok bool
	}{
		{dnsObserve{Status: true, Tenant: "shop"}, true},
		{dnsObserve{Status: true, All: true}, true},
		{dnsObserve{Status: true}, false},
		{dnsObserve{Status: true, Tenant: "shop", Query: q}, false},
		{dnsObserve{Query: q}, true},
		{dnsObserve{Query: upstreamlog.Query{Limit: 10}}, false},
		{dnsObserve{All: true, Query: q}, false},
	} {
		if c.q.valid() != c.ok {
			t.Errorf("%+v valid = %v", c.q, !c.ok)
		}
	}
}

func TestPeerDNSFailuresRefusesForeignRows(t *testing.T) {
	q := upstreamlog.Query{Tenant: "shop", Limit: 2}
	rec := upstreamlog.Record{Schema: 1, ID: "a", Node: "node-b", At: 20, LastAt: 20, Count: 1, Upstream: "1.1.1.1:53", Tenant: "shop", Kind: upstreamlog.Timeout}
	other := rec
	other.ID, other.At, other.LastAt, other.Tenant = "b", 10, 10, "blog"
	ok, _ := json.Marshal(upstreamlog.Page{Items: []upstreamlog.Record{rec}, Counts: map[string]uint64{upstreamlog.Timeout: 1}})
	if p := peerDNSFailures(ok, "node-b", q); len(p.Items) != 1 || len(p.Missing) != 0 {
		t.Fatalf("good page = %+v", p)
	}
	for _, bad := range []upstreamlog.Page{
		{Items: []upstreamlog.Record{rec, other}},
		{Items: []upstreamlog.Record{rec}, Counts: map[string]uint64{"other": 1}},
		{Items: []upstreamlog.Record{rec, rec, rec}},
	} {
		raw, _ := json.Marshal(bad)
		if p := peerDNSFailures(raw, "node-b", q); len(p.Missing) != 1 {
			t.Errorf("bad page %+v accepted", bad)
		}
	}
	if p := peerDNSFailures(ok, "node-c", q); len(p.Missing) != 1 {
		t.Error("a node's answer must hold only its own records")
	}
	if !dnsStatusFor([]upstreamlog.Status{{Tenant: "shop", Upstream: "x"}}, "shop") || dnsStatusFor([]upstreamlog.Status{{Tenant: "blog", Upstream: "x"}}, "shop") {
		t.Error("status rows must stay within the asked tenant")
	}
}

func TestDNSNoticerSendsAtMostOncePerWindow(t *testing.T) {
	var sent []string
	var later []func()
	n := &dnsNoticer{last: map[string]time.Time{}, pending: map[string]bool{},
		send:  func(tenant string, _ time.Time) { sent = append(sent, tenant) },
		after: func(_ time.Duration, f func()) { later = append(later, f) }}
	n.note("shop")
	n.note("shop")
	n.note("shop")
	n.note("")
	if len(sent) != 2 || sent[0] != "shop" || sent[1] != "" || len(later) != 1 {
		t.Fatalf("sent %q, %d waiting", sent, len(later))
	}
	later[0]()
	if len(sent) != 3 || sent[2] != "shop" {
		t.Fatalf("after the window: %q", sent)
	}
}

func TestDNSUpstreamNoticeTopic(t *testing.T) {
	for tenant, want := range map[string]string{"shop": "obs/node-a/dns/shop", "": "obs/node-a/dns"} {
		r := observability.Report{Node: "node-a", DNSUpstream: &observability.DNSUpstream{Tenant: tenant, Sequence: 1, ChangedAt: 1}}
		if got, ok := observationTopic(r); !ok || got != want {
			t.Errorf("tenant %q: topic %q, %v", tenant, got, ok)
		}
	}
}

// A change notice is stored and told to event subscribers with the tenant
// that may read it; a republished older notice does not replace a newer one.
func TestDNSUpstreamNoticeStoresAndPublishes(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bus := eventbus.New()
	sub := bus.Subscribe(16, nil)
	defer sub.Close()
	r := &Runtime{reports: db, bus: bus}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	save := func(seq, at uint64) {
		rpt := observability.Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 1, At: at,
			DNSUpstream: &observability.DNSUpstream{Tenant: "shop", Sequence: seq, ChangedAt: at}}
		rpt.Signature = ed25519.Sign(key, observability.SigningBytes(rpt))
		if !rpt.Valid() {
			t.Fatal("invalid fixture")
		}
		raw, _ := json.Marshal(rpt)
		r.reportMu.Lock()
		defer r.reportMu.Unlock()
		if err := r.storeValidatedNodeObservation(rpt, raw); err != nil {
			t.Fatal(err)
		}
	}
	save(2, 2000)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	batch, _, err := sub.Next(ctx)
	if err != nil || len(batch) != 1 || batch[0].Kind != eventbus.KindNodeObservation || batch[0].Source != "dns-upstream/shop" || batch[0].Tenant != "shop" || batch[0].Node != "node-a" {
		t.Fatalf("event = %+v, %v", batch, err)
	}
	save(1, 3000)
	raw, _ := db.Get("node-observation/node-a/dns-upstream/shop")
	if got, err := observability.Decode(raw); err != nil || got.DNSUpstream.Sequence != 2 {
		t.Fatalf("stored = %+v, %v", got.DNSUpstream, err)
	}
}
