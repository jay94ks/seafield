// SPDX-License-Identifier: Apache-2.0

package transitpath

import (
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func relays(live ...string) []Relay {
	var out []Relay
	for _, n := range []string{"r1", "r2", "r3"} {
		out = append(out, Relay{Node: n, RTT: 10 * time.Millisecond, Live: contains(live, n), LoadKnown: true})
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestExitTakesTheFirstLiveExitAndClosesWhenNoneIsLive(t *testing.T) {
	var c Chooser
	in := Input{Mode: Exit, Exits: []string{"r1", "r2"}, Relays: relays("r1", "r2", "r3")}
	if p := c.Choose(t0, in); p.Relay != "r1" {
		t.Fatalf("first exit live: %+v", p)
	}
	in.Relays = relays("r2", "r3")
	if p := c.Choose(t0.Add(time.Millisecond), in); p.Relay != "r2" {
		t.Fatalf("first exit dead, even inside a burst: %+v", p)
	}
	in.Relays = relays("r3") // r3 is a relay but not an exit
	if p := c.Choose(t0.Add(2*time.Millisecond), in); !p.Closed || p.Relay != "" || p.Reason != ReasonNoExit {
		t.Fatalf("no live exit must close, not leak through another relay: %+v", p)
	}
	in.Relays = relays("r1", "r2")
	if p := c.Choose(t0.Add(3*time.Millisecond), in); p.Relay != "r1" {
		t.Fatalf("first exit back: %+v", p)
	}
}

func TestDirectIsPreferredAndReturnsWhenItComesBack(t *testing.T) {
	var c Chooser
	in := Input{Mode: Auto, Relays: relays("r1")}
	if p := c.Choose(t0, in); p.Relay != "r1" {
		t.Fatalf("%+v", p)
	}
	in.DirectLive = true
	if p := c.Choose(t0.Add(time.Second), in); !p.Direct || p.Relay != "" {
		t.Fatalf("direct is back: %+v", p)
	}
	in.Mode = ""
	if p := c.Choose(t0.Add(2*time.Second), in); !p.Direct {
		t.Fatalf("direct needs no transit setting: %+v", p)
	}
	in.DirectLive = false
	if p := c.Choose(t0.Add(3*time.Second), in); !p.Closed || p.Reason != ReasonOff {
		t.Fatalf("off with no direct path: %+v", p)
	}
}

func TestAutoAvoidsALoadedRelayButNotInsideABurst(t *testing.T) {
	var c Chooser
	in := Input{Mode: Auto, Relays: []Relay{{Node: "r1", Live: true, LoadKnown: true, RTT: 10 * time.Millisecond}, {Node: "r2", Live: true, LoadKnown: true, RTT: 12 * time.Millisecond}}}
	if p := c.Choose(t0, in); p.Relay != "r1" {
		t.Fatalf("%+v", p)
	}
	in.Relays[0].Load = 1 // r1 is now full
	// Inside the burst (packets 10 ms apart) the flow stays.
	if p := c.Choose(t0.Add(10*time.Millisecond), in); p.Relay != "r1" || p.Reason != ReasonHeldByGap {
		t.Fatalf("a flow moved inside a flowlet: %+v", p)
	}
	// After a gap it moves, but a move just made damps the next one.
	if p := c.Choose(t0.Add(3*time.Second), in); p.Relay != "r2" {
		t.Fatalf("a quiet flow did not leave the loaded relay: %+v", p)
	}
	in.Relays[0].Load, in.Relays[1].Load = 0, 1
	if p := c.Choose(t0.Add(3*time.Second+500*time.Millisecond), in); p.Relay != "r2" || p.Reason != ReasonHeldByFlap {
		t.Fatalf("a flapping path moved the flow again at once: %+v", p)
	}
	if p := c.Choose(t0.Add(6*time.Second), in); p.Relay != "r1" {
		t.Fatalf("after the damping time the flow follows the better relay: %+v", p)
	}
}

func TestAutoDoesNotMoveForASmallGain(t *testing.T) {
	var c Chooser
	in := Input{Mode: Auto, Relays: []Relay{{Node: "r1", Live: true, LoadKnown: true, RTT: 10 * time.Millisecond}, {Node: "r2", Live: true, LoadKnown: true, RTT: 11 * time.Millisecond}}}
	c.Choose(t0, in)
	in.Relays[0].RTT, in.Relays[1].RTT = 11*time.Millisecond, 10*time.Millisecond
	if p := c.Choose(t0.Add(5*time.Second), in); p.Relay != "r1" {
		t.Fatalf("moved for a gain under the hysteresis: %+v", p)
	}
}

func TestAutoClosesWhenNoRelayIsLive(t *testing.T) {
	var c Chooser
	if p := c.Choose(t0, Input{Mode: Auto, Relays: relays()}); !p.Closed || p.Reason != ReasonNoRelay {
		t.Fatalf("%+v", p)
	}
}

// Every node that has the same input and the same history decides the same.
func TestTheSameInputGivesTheSameDecision(t *testing.T) {
	in := Input{Mode: Auto, Relays: []Relay{{Node: "r2", Live: true, LoadKnown: true, RTT: 5 * time.Millisecond}, {Node: "r1", Live: true, LoadKnown: true, RTT: 5 * time.Millisecond}}}
	var a, b Chooser
	if pa, pb := a.Choose(t0, in), b.Choose(t0, in); pa != pb || pa.Relay != "r1" {
		t.Fatalf("%+v %+v", pa, pb)
	}
}

// A relay nobody reported on is unknown, not idle: a flow on a relay known to
// be at 0.3 stays against an unknown one with the same delay.
func TestAnUnknownLoadIsNotIdle(t *testing.T) {
	var c Chooser
	in := Input{Mode: Auto, Relays: []Relay{{Node: "r1", Live: true, LoadKnown: true, Load: 0.3, RTT: 10 * time.Millisecond}, {Node: "r2", Live: true, RTT: 10 * time.Millisecond}}}
	if p := c.Choose(t0, in); p.Relay != "r1" {
		t.Fatalf("%+v", p)
	}
	if p := c.Choose(t0.Add(10*time.Second), in); p.Relay != "r1" {
		t.Fatalf("a flow jumped to a relay it knows nothing about: %+v", p)
	}
	// Known to be idle, the other relay is better and the flow follows it.
	in.Relays[1].LoadKnown = true
	if p := c.Choose(t0.Add(20*time.Second), in); p.Relay != "r2" {
		t.Fatalf("%+v", p)
	}
}

// A constant flow never has a quiet gap and stays on its relay; a second flow
// of the same pair, with gaps, moves off the loaded relay.
func TestOneConstantFlowStaysWhileAnotherOfThePairMoves(t *testing.T) {
	var f Flows
	in := Input{Mode: Auto, Relays: []Relay{{Node: "r1", Live: true, LoadKnown: true, RTT: 10 * time.Millisecond}, {Node: "r2", Live: true, LoadKnown: true, RTT: 12 * time.Millisecond}}}
	const busy, other = 1, 2
	now := t0
	f.Choose(busy, now, in)
	f.Choose(other, now, in)
	in.Relays[0].Load = 1
	var busyPick, otherPick Pick
	for i := 0; i < 400; i++ { // 4 s of a packet every 10 ms on the busy flow
		now = now.Add(10 * time.Millisecond)
		busyPick = f.Choose(busy, now, in)
		if i%100 == 99 { // the other flow sends in short bursts after gaps
			otherPick = f.Choose(other, now, in)
		}
	}
	if busyPick.Relay != "r1" {
		t.Fatalf("a constant flow moved: %+v", busyPick)
	}
	if otherPick.Relay != "r2" {
		t.Fatalf("a flow with gaps stayed on the loaded relay: %+v", otherPick)
	}
}

// The table is bounded: idle flows are forgotten (looked for once a second),
// and when it is full new flows share one Chooser, told once on entry and once
// on exit; it leaves "full" only below three quarters of Max.
func TestTheFlowTableIsBoundedAndTellsOnceWhenFull(t *testing.T) {
	var events []bool
	f := Flows{Max: 4, Idle: 10 * time.Second, OnFull: func(full bool) { events = append(events, full) }}
	in := Input{Mode: Auto, Relays: relays("r1")}
	now := t0
	for i := 1; i <= 4; i++ {
		f.Choose(uint64(i), now, in)
	}
	for i := 0; i < 5; i++ {
		now = now.Add(time.Millisecond)
		if p := f.Choose(uint64(10+i), now, in); p.Relay != "r1" {
			t.Fatalf("%+v", p)
		}
	}
	if f.Len() != 4 || len(events) != 1 || !events[0] {
		t.Fatalf("len %d events %v", f.Len(), events)
	}
	// Flow 1 idles out while 2..4 stay active: a slot is free, but 3 of 4 is
	// not below three quarters, so the table stays full: no flip, no new log.
	base := now
	for _, d := range []time.Duration{5 * time.Second, 10500 * time.Millisecond} {
		for i := 2; i <= 4; i++ {
			f.Choose(uint64(i), base.Add(d), in)
		}
	}
	now = base.Add(10500 * time.Millisecond)
	if f.Len() != 3 || len(events) != 1 {
		t.Fatalf("len %d events %v", f.Len(), events)
	}
	// Most flows end: below three quarters, room is told once.
	now = now.Add(11 * time.Second)
	f.Choose(2, now, in)
	if f.Len() != 1 || len(events) != 2 || events[1] {
		t.Fatalf("len %d events %v", f.Len(), events)
	}
}

// Sweeping does not walk the table per packet: within a second an idle flow
// stays, and one sweep after that removes it.
func TestIdleFlowsAreSweptAtMostOncePerSecond(t *testing.T) {
	f := Flows{Max: 8, Idle: 1200 * time.Millisecond}
	in := Input{Mode: Auto, Relays: relays("r1")}
	f.Choose(1, t0, in)
	f.Choose(2, t0.Add(500*time.Millisecond), in) // swept at t0, next sweep after 1 s
	if f.Len() != 2 {
		t.Fatalf("len %d", f.Len())
	}
	f.Choose(3, t0.Add(1500*time.Millisecond), in) // sweep: flow 1 idle for 1.5 s
	if f.Len() != 2 {
		t.Fatalf("an idle flow was not swept: %d", f.Len())
	}
}
