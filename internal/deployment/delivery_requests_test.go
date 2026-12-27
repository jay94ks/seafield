// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"testing"

	"gopkg.in/yaml.v3"
)

// requestsDelivery runs a CD app with one ingress line. The line writes
// `requests: 32` when written is true.
func requestsDelivery(t *testing.T, written bool) *deliveryFixture {
	t.Helper()
	f := newDeliveryFixture(t, "automatic")
	f.ctx.Features[FeatureIngressRouteSet], f.ctx.Features[FeatureIngressRouteRequests] = true, true
	c, err := ParseCompose(f.body)
	if err != nil {
		t.Fatal(err)
	}
	limits := DefaultRouteLimits
	if written {
		limits.Requests, limits.RequestsGiven = 32, true
	}
	c.Sfc.Delivery.Sync.Prune = true
	c.Sfc.Ingress = &IngressDeclaration{Node: srvB, Runtime: DefaultIngressRuntime,
		Routes: []IngressRouteDeclaration{{Host: "app.test", Path: "/", Service: "db", Port: 3306, HealthPath: "/readyz", Node: srvB, Gateway: "external", Limits: &limits}}}
	if f.body, err = yaml.Marshal(c); err != nil {
		t.Fatal(err)
	}
	f.saveDelivery(NewDelivery(f.f.c, f.ctx, f.body))
	f.receive(f.body)
	f.start("first")
	f.completeDelivery()
	return f
}

// A new commit of an app that writes `requests` is synced, its containers are
// stopped first, and the transition goes on to run the new ones.
func TestACDCommitWithAWrittenRequestsContinuesAfterItsStop(t *testing.T) {
	f := requestsDelivery(t, true)
	f.receive(f.imageChange("b"))
	f.saveDelivery(f.d.SyncAutomatic(f.d.Revision(), f.f.c, f.ctx, "second", "submitter", 1))
	if _, pending := f.d.Transition(); !pending {
		t.Fatal("the new image was not replaced by a stop first")
	}
	f.closeTargets()
	f.finishRetirement()
	f.continueTransition()
	plan := f.e.d.Plan
	if !hasWrittenRequests(plan.Input) {
		t.Fatal("the continued plan lost the written requests")
	}
	f.completeDelivery()
	if _, pending := f.d.Transition(); pending {
		t.Fatal("the transition did not end")
	}
}

// What a stored record is judged to be comes from its bytes: the same record
// is accepted with the parsed file cached, without it, and after a decode.
func TestACDRecordWithAWrittenRequestsDoesNotDependOnTheCache(t *testing.T) {
	for _, written := range []bool{true, false} {
		f := requestsDelivery(t, written)
		f.receive(f.imageChange("b"))
		raw, err := f.d.Encode()
		if err != nil {
			t.Fatal(err)
		}
		check := func(name string) {
			t.Helper()
			d, err := DecodeDelivery(raw)
			if err != nil {
				t.Fatal(written, name, err)
			}
			if d.d.Candidate == nil || !d.validCandidate(*d.d.Candidate) {
				t.Fatal(written, name, "the candidate does not agree with its file")
			}
			again, err := d.Encode()
			if err != nil || !bytes.Equal(raw, again) {
				t.Fatal(written, name, "the record changed its bytes", err)
			}
		}
		check("warm")
		check("warm again")
		forget := func() {
			parsedDeliveryArtifacts.mu.Lock()
			parsedDeliveryArtifacts.entries, parsedDeliveryArtifacts.bytes = nil, 0
			parsedDeliveryArtifacts.mu.Unlock()
		}
		forget()
		check("cold")
		check("cached from the cold read")
	}
}
