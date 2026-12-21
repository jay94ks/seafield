// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
)

// linkAfterRemoteClose dials a to b, lets b close the connection with msg and
// returns a's link observation once it is down.
func linkAfterRemoteClose(t *testing.T, msg string, then ...func(left *Transport, bp Peer, ctx context.Context)) (shutdownAt, changedAt uint64) {
	t.Helper()
	a, e := identity.Ephemeral()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(a.Private)
	b, e := identity.Ephemeral()
	if e != nil {
		t.Fatal(e)
	}
	defer clear(b.Private)
	peers := map[Identity]Peer{Identity(a.Public): {ID: "a", Policy: Policy{Key: Identity(a.Public), Member: true, Report: true, Read: true, Respond: true}}, Identity(b.Public): {ID: "b", Policy: Policy{Key: Identity(b.Public), Member: true, Report: true, Read: true, Respond: true}}}
	lookup := func(k Identity) (Peer, bool) { p, ok := peers[k]; return p, ok }
	left, e := NewTransport(a, [32]byte{42}, lookup)
	if e != nil {
		t.Fatal(e)
	}
	defer left.Close()
	right, e := NewTransport(b, [32]byte{42}, lookup)
	if e != nil {
		t.Fatal(e)
	}
	defer right.Close()
	if e = left.Listen("127.0.0.1:0"); e != nil {
		t.Fatal(e)
	}
	if e = right.Listen("127.0.0.1:0"); e != nil {
		t.Fatal(e)
	}
	ap, bp := peers[Identity(a.Public)], peers[Identity(b.Public)]
	ap.Endpoint, bp.Endpoint = left.Addr().String(), right.Addr().String()
	peers[ap.Key], peers[bp.Key] = ap, bp
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, e = left.Dial(ctx, bp); e != nil {
		t.Fatal(e)
	}
	var carrier *Session
	for carrier == nil {
		right.mu.Lock()
		carrier = right.channelOf(ap.Key)
		right.mu.Unlock()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if e = carrier.conn.CloseWithError(0, msg); e != nil {
		t.Fatal(e)
	}
	for {
		// The signal is noted when the session ends, a moment after the link
		// goes down: wait for it when it is expected.
		if l, ok := left.LinkObservation("a", bp); ok && l.State == "down" && (l.ShutdownAt != 0 || msg != shutdownMessage) {
			time.Sleep(50 * time.Millisecond) // a late note would show now
			l, _ = left.LinkObservation("a", bp)
			for _, f := range then {
				f(left, bp, ctx)
			}
			return l.ShutdownAt, l.LastChangeAt
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
}

// A peer that closes with its shutdown signal makes the down a planned stop;
// any other end (here an application close with another message, the same path
// an idle timeout or a crash takes: no signal) does not.
func TestLinkDownAfterAShutdownSignalIsPlanned(t *testing.T) {
	shutdownAt, changedAt := linkAfterRemoteClose(t, shutdownMessage)
	if shutdownAt == 0 || shutdownAt+plannedStopWindowMillis < changedAt {
		t.Fatalf("shutdown signal not reported as a planned stop: %d %d", shutdownAt, changedAt)
	}
	if shutdownAt, _ := linkAfterRemoteClose(t, "something else"); shutdownAt != 0 {
		t.Fatal("a close without the shutdown signal was reported as planned")
	}
}

// A planned stop does not outlive the reconnect: the link is up again, and a
// later loss without the signal is an ordinary outage.
func TestReconnectClearsThePlannedStop(t *testing.T) {
	linkAfterRemoteClose(t, shutdownMessage, func(left *Transport, bp Peer, ctx context.Context) {
		if _, err := left.ReconnectBrokenMember(ctx, "a", bp); err != nil {
			t.Fatal(err)
		}
		l, ok := left.LinkObservation("a", bp)
		if !ok || l.State == "down" || l.ShutdownAt != 0 {
			t.Fatal("the planned stop outlived the reconnect", l)
		}
		left.mu.Lock()
		cleared := left.peerOf(bp.Key).link.shutdownAt == 0
		left.mu.Unlock()
		if !cleared {
			t.Fatal("the shutdown mark was kept after the link came back")
		}
	})
}
