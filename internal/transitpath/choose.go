// SPDX-License-Identifier: Apache-2.0

// Package transitpath decides which path user packets of one network take to
// one peer: the direct path, or a relay of the network's transit setting. It
// is a pure function of committed settings, live relay facts and the previous
// choice, so every node that has the same input makes the same decision.
package transitpath

import (
	"slices"
	"time"
)

// Modes of a network's transit setting (tenancy.NetworkTransit.Mode).
const (
	Auto = "auto"
	Exit = "exit"
)

// Timing of the choice.
const (
	// FlowletGap is how long a flow must have been quiet before it may move
	// to another relay: moving inside a burst would reorder packets.
	FlowletGap = 50 * time.Millisecond
	// DampFor is how long after a move a voluntary move is held back, so a
	// path that flaps cannot make the flow flap with it.
	DampFor = 2 * time.Second
	// LoadPenalty is the delay a fully loaded relay is charged in auto mode.
	LoadPenalty = 100 * time.Millisecond
	// Hysteresis is the part of its score a better relay must save before
	// a flow leaves the one it is on.
	Hysteresis = 0.2
)

// Relay is what a node knows live about one relay of the permit.
type Relay struct {
	Node string
	Live bool
	RTT  time.Duration
	// Load is the relay's reported load, 0 (idle) to 1 (at its Rate), valid
	// only when LoadKnown. A relay reports only to nodes with flows through
	// it, so a relay not used yet is unknown, never idle.
	Load      float64
	LoadKnown bool
}

// Input is everything one decision reads.
type Input struct {
	// Mode is "" (no transit), Auto or Exit.
	Mode  string
	Exits []string
	// DirectLive says the direct path to the peer is up.
	DirectLive bool
	Relays     []Relay
	// Relay paths carry IPv4 only (Jay, 2026-12-22; IPv6 over relays is
	// postponed past 0.2.0): the plane judges the IP version per packet and
	// asks the Chooser only for IPv4 packets, so Input has no IPv6 field.
}

// Reason says why a decision is what it is, in fixed words.
type Reason string

const (
	ReasonDirect     Reason = "direct"
	ReasonRelay      Reason = "relay"
	ReasonOff        Reason = "transit-off"
	ReasonNoExit     Reason = "no-live-exit"
	ReasonNoRelay    Reason = "no-live-relay"
	ReasonHeldByGap  Reason = "relay-held"
	ReasonHeldByFlap Reason = "relay-damped"
)

// Pick is a decision. Relay is empty for the direct path and for Closed.
// Closed means no path: nothing leaves (fail closed).
type Pick struct {
	Direct bool
	Relay  string
	Closed bool
	Reason Reason
}

// Chooser keeps the previous choice of one flow group (one network and one
// peer) so a flow sticks to its relay and a flapping path is damped.
type Chooser struct {
	relay    string
	lastSeen time.Time
	movedAt  time.Time
}

// Choose decides the path for a packet at now and records that the flow was
// active. It never moves a flow to another relay inside a burst unless its
// current relay can no longer be used.
func (c *Chooser) Choose(now time.Time, in Input) Pick {
	quiet := c.lastSeen.IsZero() || now.Sub(c.lastSeen) >= FlowletGap
	c.lastSeen = now
	if in.DirectLive {
		c.relay = ""
		return Pick{Direct: true, Reason: ReasonDirect}
	}
	switch in.Mode {
	case Auto, Exit:
	default:
		c.relay = ""
		return Pick{Closed: true, Reason: ReasonOff}
	}
	best, ok := c.best(in)
	if !ok {
		c.relay = ""
		if in.Mode == Exit {
			return Pick{Closed: true, Reason: ReasonNoExit}
		}
		return Pick{Closed: true, Reason: ReasonNoRelay}
	}
	if in.Mode == Exit {
		// The first live exit in order is the rule, not a preference.
		return c.move(now, best)
	}
	cur, found := relayOf(in.Relays, c.relay)
	if c.relay == "" || !found || !cur.Live {
		return c.move(now, best)
	}
	if best == c.relay {
		return Pick{Relay: c.relay, Reason: ReasonRelay}
	}
	bestRelay, _ := relayOf(in.Relays, best)
	if score(bestRelay) > score(cur)*(1-Hysteresis) {
		return Pick{Relay: c.relay, Reason: ReasonRelay}
	}
	if !quiet {
		return Pick{Relay: c.relay, Reason: ReasonHeldByGap}
	}
	if now.Sub(c.movedAt) < DampFor {
		return Pick{Relay: c.relay, Reason: ReasonHeldByFlap}
	}
	return c.move(now, best)
}

func (c *Chooser) move(now time.Time, to string) Pick {
	if c.relay != to {
		c.relay, c.movedAt = to, now
	}
	return Pick{Relay: to, Reason: ReasonRelay}
}

// best is the relay the rules pick with no history: for exit the first live
// exit in order (a relay not in Relays is not live), for auto the best score,
// ties by node name.
func (c *Chooser) best(in Input) (string, bool) {
	if in.Mode == Exit {
		for _, e := range in.Exits {
			if r, ok := relayOf(in.Relays, e); ok && r.Live {
				return e, true
			}
		}
		return "", false
	}
	live := make([]Relay, 0, len(in.Relays))
	for _, r := range in.Relays {
		if r.Live {
			live = append(live, r)
		}
	}
	if len(live) == 0 {
		return "", false
	}
	slices.SortFunc(live, func(a, b Relay) int {
		switch sa, sb := score(a), score(b); {
		case sa < sb:
			return -1
		case sa > sb:
			return 1
		}
		switch {
		case a.Node < b.Node:
			return -1
		case a.Node > b.Node:
			return 1
		}
		return 0
	})
	return live[0].Node, true
}

func relayOf(rs []Relay, node string) (Relay, bool) {
	for _, r := range rs {
		if r.Node == node {
			return r, true
		}
	}
	return Relay{}, false
}

// score is lower for a better relay: its delay plus a charge for its load.
func score(r Relay) float64 {
	load := min(max(r.Load, 0), 1)
	if !r.LoadKnown {
		// Unknown counts as half loaded: a relay never reported by is no
		// better than a known one at 0.5, so flows do not jump to it.
		load = 0.5
	}
	return float64(r.RTT) + load*float64(LoadPenalty)
}
