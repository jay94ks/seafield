// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"
)

// The turn ends while an automatic renewal waits for its TXT record: the CA is
// asked nothing more and the record is taken away.
func TestAutomaticRenewalEndsWithTheTurn(t *testing.T) {
	f, _, ca, _ := acmeFixture(t)
	acct := newAccount(t, f)
	if code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "shop", "names": []string{"shop.example.com"}, "account": acct}); code != 201 {
		t.Fatalf("add cert: %d %v", code, out)
	}
	f.do("POST", "/api/v1/acme/certs/shop/issue", map[string]any{"opId": "a1b2c3d4-0000-4000-8000-0000000000c1"})
	if o := lastOrder(waitCert(t, f, "shop")); o["state"] != "done" {
		t.Fatalf("issue: %v", o)
	}
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000c2", true, true)

	turn, end := context.WithCancel(context.Background())
	defer end()
	f.srv.opt.Writer = func(context.Context) (context.Context, context.CancelFunc, bool) {
		ctx, cancel := context.WithCancel(turn)
		return ctx, cancel, turn.Err() == nil
	}
	zone := &zoneResolver{f: f, lag: 1 << 30}
	f.srv.opt.Resolver = zone
	f.srv.opt.ACMEPropagation = time.Minute
	c, err := f.store.GetACMECert("shop")
	if err != nil {
		t.Fatal(err)
	}
	c.NextRenew, c.NextTry = time.Now().Add(-time.Hour), time.Time{}
	if err := f.store.PutACMECert(c); err != nil {
		t.Fatal(err)
	}
	f.srv.acmeTick()
	for stop := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		zone.mu.Lock()
		asked := zone.txt
		zone.mu.Unlock()
		if asked > 0 {
			break
		}
		if time.Now().After(stop) {
			t.Fatal("the renewal never waited for its record")
		}
	}
	issued := ca.Issued()
	end()
	out := waitCert(t, f, "shop")
	if o := lastOrder(out); o["state"] != "failed" {
		t.Fatalf("renewal went on: %v", o)
	}
	if ca.Issued() != issued {
		t.Fatal("the CA issued after the turn ended")
	}
	if vals, _ := f.srv.TXTLookup(context.Background(), "_acme-challenge.shop.example.com"); len(vals) != 0 {
		t.Fatalf("TXT left: %v", vals)
	}
}

// What an event starts ends with the turn, and nothing starts without one.
func TestEventWorkEndsWithTheTurn(t *testing.T) {
	f, _ := newFakeFixture(t)
	turn, end := context.WithCancel(context.Background())
	defer end()
	f.srv.opt.Writer = func(context.Context) (context.Context, context.CancelFunc, bool) {
		ctx, cancel := context.WithCancel(turn)
		return ctx, cancel, turn.Err() == nil
	}
	cut := make(chan struct{})
	f.srv.background(func(ctx context.Context) {
		<-ctx.Done()
		close(cut)
	})
	end()
	select {
	case <-cut:
	case <-time.After(5 * time.Second):
		t.Fatal("the work went on")
	}
	f.srv.background(func(context.Context) { t.Error("work started without the turn") })
	f.srv.hooks.wg.Wait()
}

// A server that is not the writer keeps the record in the cluster but puts
// nothing at the provider and shows no state of its own.
func TestNonWriterDoesNotPublish(t *testing.T) {
	f, world, _ := dnsFixture(t)
	op := opSeq("d5e0c0df")
	fakeLogin(t, f, "admin")
	code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []map[string]any{{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("domain: %d %v", code, out)
	}
	addExampleDomain(t, f)
	fakeLogin(t, f, "admin")
	f.srv.opt.Writer = func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
		return ctx, func() {}, false
	}
	path := "/api/v1/dns/domains/example.com/cluster-records"
	before := world.Applies()
	if code, out := f.do("PATCH", path, map[string]any{"opId": op(), "op": "record-add", "record": map[string]any{"id": "api-a", "name": "api", "kind": "host-v4", "ttl": 60, "slots": []map[string]any{{"id": "s1", "manual": true, "sourceText": "203.0.113.8"}}}}); opState(t, code, out) != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	if code, out := f.do("POST", path+"/sync", nil); code != 503 || errCode(out) != "not-writer" {
		t.Fatalf("sync: %d %v", code, out)
	}
	_, doc := f.do("GET", path, nil)
	if doc["publish"] != nil || world.Applies() != before {
		t.Fatalf("publish %v, applies %d", doc["publish"], world.Applies()-before)
	}
}
