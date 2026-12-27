// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A report that did not arrive must not be remembered as sent: it goes out
// again after its backoff (a gateway left with no backend for good, hsim-sfc
// 2026-12-15).
func TestLiveReportThatDidNotArriveIsSentAgain(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, Mesh: mesh, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	k := liveSentKey{gateway: [32]byte{7}, key: "ingress/app/t/a/http/x", service: "s", task: "t", generation: 5}
	b := ingress.BackendSpec{Task: "t", Generation: 5}

	r.sendLiveBackend(k, b, false)
	first := r.liveBackends.sent[k]
	if !first.failed || first.retryAt.IsZero() {
		t.Fatalf("a report to an unknown gateway was recorded as sent: %+v", first)
	}
	r.sendLiveBackend(k, b, false)
	if again := r.liveBackends.sent[k]; again.failed != first.failed || again.backoff != first.backoff || !again.retryAt.Equal(first.retryAt) || again.digest != first.digest {
		t.Fatal("retried before its backoff passed")
	}
	r.liveBackends.mu.Lock()
	e := r.liveBackends.sent[k]
	e.retryAt = time.Now().Add(-time.Second)
	r.liveBackends.sent[k] = e
	r.liveBackends.mu.Unlock()
	r.sendLiveBackend(k, b, false)
	second := r.liveBackends.sent[k]
	if !second.failed || second.backoff <= first.backoff || !second.retryAt.After(time.Now()) {
		t.Fatalf("no second attempt with a longer backoff: first %+v second %+v", first, second)
	}
}

// With no state change afterwards, the failed report still wakes the pass
// after its backoff, and a gone report that did not arrive is kept and sent
// again, then forgotten when the gateway is no longer a member.
func TestFailedReportWakesThePassAndGoneReportsAreKept(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, Mesh: mesh, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	k := liveSentKey{gateway: [32]byte{7}, key: "ingress/app/t/a/http/x", service: "s", task: "t", generation: 5}
	r.sendLiveBackend(k, ingress.BackendSpec{Task: "t", Generation: 5}, false)
	select {
	case <-r.moduleWake:
	case <-time.After(3 * time.Second):
		t.Fatal("a failed report did not wake the pass after its backoff")
	}

	r.sendGone(k, liveSent{})
	if e, ok := r.liveBackends.gone[k]; !ok || !e.failed {
		t.Fatalf("a gone report that did not arrive was not kept: %+v", r.liveBackends.gone)
	}
	r.retryGone(map[liveSentKey]bool{})
	if len(r.liveBackends.gone) != 0 {
		t.Fatal("a gone report to a gateway that is not a member stayed")
	}
}
