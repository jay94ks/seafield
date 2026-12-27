// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func waitForMsg(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for", what)
		}
	}
}

// A member tells its direct peers which members it reaches when that set
// changes, and says nothing while it stays the same: no timer sends it.
func TestReachIsReportedWhenItChangesAndNeverOnATimer(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	// The relay reaches both ends and both ends hear it.
	want := []Identity{n.pa.Key, n.pb.Key}
	slices.SortFunc(want, func(x, y Identity) int { return slices.Compare(x[:], y[:]) })
	waitForMsg(t, "a to hear the relay's reach", func() bool { return slices.Equal(n.a.ReachOf(n.pv.Key), want) })
	waitForMsg(t, "b to hear the relay's reach", func() bool { return slices.Equal(n.b.ReachOf(n.pv.Key), want) })
	// Once settled, nothing is sent while nothing changes.
	time.Sleep(300 * time.Millisecond)
	before := n.v.reach.sends.Load() + n.a.reach.sends.Load() + n.b.reach.sends.Load()
	time.Sleep(1500 * time.Millisecond)
	if after := n.v.reach.sends.Load() + n.a.reach.sends.Load() + n.b.reach.sends.Load(); after != before {
		t.Fatalf("an idle node sent %d reach reports", after-before)
	}
	// b leaves: the relay's reach shrinks and a hears it, without a timer.
	n.b.Close()
	waitForMsg(t, "a to hear that the relay lost b", func() bool { return !slices.Contains(n.a.ReachOf(n.pv.Key), n.pb.Key) && n.a.ReachOf(n.pv.Key) != nil })
}

// With transit off a node keeps no reach and says so in its status.
func TestTransitOffKeepsNoReachAndSaysWhy(t *testing.T) {
	n := newThreeNodes(t)
	if got := n.a.TransitSummary(); got != "transit off: no permit book" {
		t.Fatal(got)
	}
	time.Sleep(300 * time.Millisecond)
	if n.a.reach.sends.Load() != 0 || n.a.ReachOf(n.pv.Key) != nil {
		t.Fatal("a node with transit off sent or kept reach")
	}
	n.a.SetTransitPolicy(allowAll())
	if got := n.a.TransitSummary(); got != "transit on" {
		t.Fatal(got)
	}
}

// A dial that fails on the direct path goes through a relay that reaches the
// member, and tries the direct path again until it works.
func TestDialFallsBackToARelayAndReturnsToTheDirectPath(t *testing.T) {
	defer func(a, b time.Duration) { transitRetry, transitRetryMax = a, b }(transitRetry, transitRetryMax)
	transitRetry, transitRetryMax = 100*time.Millisecond, 200*time.Millisecond
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.waitUsable(t, n.a)
	waitForMsg(t, "a to hear the relay reach b", func() bool { return slices.Contains(n.a.ReachOf(n.pv.Key), n.pb.Key) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// b has no endpoint: the direct dial fails, the relay carries the session.
	s, err := n.a.Dial(ctx, n.pb)
	if err != nil {
		t.Fatal(err)
	}
	if s.Via() != "relay" || s.Peer().ID != "node-b" {
		t.Fatalf("session via %q peer %q", s.Via(), s.Peer().ID)
	}
	// b becomes reachable: the retry opens the direct path and it wins.
	n.setEndpoint(n.pb.Key, n.b.Addr().String())
	waitForMsg(t, "the direct path to return", func() bool {
		n.a.mu.Lock()
		defer n.a.mu.Unlock()
		return n.a.channelOf(n.pb.Key).live() && n.a.channelOf(n.pb.Key).via == ""
	})
	waitForMsg(t, "the retry loop to end", func() bool {
		n.a.reach.mu.Lock()
		defer n.a.reach.mu.Unlock()
		return !n.a.reach.retrying[n.pb.Key] && !n.a.reach.onTransit[n.pb.Key]
	})
}

// Without a relay that reaches the member, or with transit off, the direct
// error stands and the reason is named.
func TestDialKeepsTheDirectErrorWhenNoRelayReaches(t *testing.T) {
	n := newThreeNodes(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var unreachable *PeerUnreachableError
	if _, err := n.a.Dial(ctx, n.pb); !errors.As(err, &unreachable) {
		t.Fatal("transit off:", err)
	}
	n.a.SetTransitPolicy(allowAll()) // on, but nobody has reported reaching b
	if _, err := n.a.Dial(ctx, n.pb); !errors.As(err, &unreachable) {
		t.Fatal("no relay:", err)
	}
	if got := n.a.TransitReasonOf(n.pb.Key); got != TransitNoRoute {
		t.Fatalf("reason %q", got)
	}
}

// The relay keeps one flow per pair, charges each to the node budget, drops
// a pair past the share with its named reason, and gives the unit back when
// the flow has been idle.
func TestRelayFlowsAreChargedToTheNodeBudget(t *testing.T) {
	n := newThreeNodes(t)
	n.v.transit.flows.idle = 150 * time.Millisecond
	ch := &countCharger{limit: 1}
	n.v.SetFlowCharger(ch)
	if got := n.v.admitFlow(n.pa.Key, n.pb.Key, MaxTransitFlows); got != TransitUsable {
		t.Fatal(got)
	}
	if got := n.v.admitFlow(n.pa.Key, n.pb.Key, MaxTransitFlows); got != TransitUsable || n.v.FlowCount() != 1 || ch.used.Load() != 1 || ch.bytes.Load() != TransitFlowBytes {
		t.Fatal("the same pair is one flow:", got, n.v.FlowCount(), ch.used.Load())
	}
	if got := n.v.admitFlow(n.pb.Key, n.pa.Key, MaxTransitFlows); got != TransitBudgetUsed || n.v.FlowCount() != 1 {
		t.Fatal("a pair past the share was kept:", got)
	}
	waitForMsg(t, "the idle flow to go", func() bool { return n.v.FlowCount() == 0 && ch.used.Load() == 0 && ch.bytes.Load() == 0 })
	if got := n.v.admitFlow(n.pb.Key, n.pa.Key, MaxTransitFlows); got != TransitUsable {
		t.Fatal("the freed unit was not usable:", got)
	}
	n.v.SetFlowCharger(nil)
}

type countCharger struct {
	limit       int64
	used, bytes atomic.Int64
}

func (c *countCharger) Use(b int64) error {
	if c.used.Add(1) > c.limit {
		c.used.Add(-1)
		return errors.New("share used up")
	}
	c.bytes.Add(b)
	return nil
}
func (c *countCharger) Release(b int64) { c.used.Add(-1); c.bytes.Add(-b) }

// A session that reports its reach again and again keeps one cleanup, not one
// per report.
func TestAcceptReachRegistersOneCleanupPerSession(t *testing.T) {
	n := newThreeNodes(t)
	n.a.SetTransitPolicy(allowAll())
	s := n.a.directSession(n.pv.Key)
	if s == nil {
		t.Fatal("no session")
	}
	body := []byte(`{"Schema":1,"Keys":[]}`)
	for i := 0; i < 5; i++ {
		if err := n.a.AcceptReach(s, body); err != nil {
			t.Fatal(err)
		}
	}
	if got := n.a.reach.cleanups.Load(); got != 1 {
		t.Fatalf("%d cleanups for one session", got)
	}
	// The heard entry is the session's and goes with it.
	n.a.reach.mu.Lock()
	heard := n.a.reach.heard[n.pv.Key].session == s
	n.a.reach.mu.Unlock()
	if !heard {
		t.Fatal("not heard")
	}
	n.v.Close()
	waitForMsg(t, "the session's reach to go", func() bool {
		n.a.reach.mu.Lock()
		defer n.a.reach.mu.Unlock()
		_, ok := n.a.reach.heard[n.pv.Key]
		return !ok
	})
}
