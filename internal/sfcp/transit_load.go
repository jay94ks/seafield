// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// A relay tells the nodes that have flows through it how loaded it is, so
// their path choice (transitpath) can avoid a relay that is nearly at its
// Rate. The report is live only: nothing is written to Raft, it goes only to
// a node with a flow through this relay, and it is sent on a timer only while
// such flows exist.
var (
	transitLoadEvery = 5 * time.Second
	// A report older than transitLoadStale is not used: the relay may be gone.
	transitLoadStale = 3 * transitLoadEvery
)

const transitLoadSchema = 1

type transitLoadBody struct {
	Schema int `json:"schema"`
	// Load is the part of the relay's Rate used over the last interval, in
	// thousandths (0..1000).
	Load int `json:"load"`
}

type relayLoad struct {
	load int
	at   time.Time
}

// RelayLoad is the load a relay reported, 0 (idle) to 1 (at its Rate); ok is
// false when it never reported or the report is stale.
func (t *Transport) RelayLoad(via Identity) (load float64, ok bool) {
	v, found := t.transit.loads.Load(via)
	if !found {
		return 0, false
	}
	r := v.(relayLoad)
	if time.Since(r.at) > transitLoadStale {
		return 0, false
	}
	return float64(r.load) / 1000, true
}

// AcceptTransitLoad takes one load report from s. Only a member's direct
// session is believed: a report that came through another relay says nothing
// about this one.
func (t *Transport) AcceptTransitLoad(s *Session, b []byte) error {
	if s == nil || !t.isMember(s) || s.via != "" {
		if s != nil {
			logsub.Changed(logsub.SFCP, "transit-load-accept/"+hex.EncodeToString(s.peer.Key[:6]), "sfcp: a transit load report of %x is refused: the sender is not a member with a direct session", s.peer.Key[:4])
		}
		return ErrAdmission
	}
	var body transitLoadBody
	if err := json.Unmarshal(b, &body); err != nil || body.Schema != transitLoadSchema || body.Load < 0 || body.Load > 1000 {
		logsub.Changed(logsub.SFCP, "transit-load-accept/"+hex.EncodeToString(s.peer.Key[:6]), "sfcp: a transit load report of %x is malformed", s.peer.Key[:4])
		return ErrFrame
	}
	logsub.ClearChanged(logsub.SFCP, "transit-load-accept/"+hex.EncodeToString(s.peer.Key[:6]))
	t.transit.loads.Store(s.peer.Key, relayLoad{load: body.Load, at: time.Now()})
	return nil
}

// flowPeers are the nodes that have a flow through this relay now.
func (t *Transport) flowPeers() []Identity {
	f := &t.transit.flows
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[Identity]bool{}
	var out []Identity
	for k := range f.m {
		for _, id := range []Identity{k.from, k.to} {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// startTransitLoad starts the loop that reports this relay's load.
func (t *Transport) startTransitLoad() {
	if t.ctx == nil {
		return
	}
	if !t.transit.loadRunning.CompareAndSwap(false, true) {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer t.wg.Done()
		last := t.transit.relayedBytes.Load()
		lastAt := time.Now()
		tick := time.NewTicker(transitLoadEvery)
		defer tick.Stop()
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-tick.C:
			}
			t.closeIdleTransit()
			now := t.transit.relayedBytes.Load()
			// The load is over the time that really passed since the last
			// report, not the nominal interval (a busy node ticks late).
			at := time.Now()
			t.sendTransitLoad(now-last, at.Sub(lastAt))
			last, lastAt = now, at
		}
	}()
}

// sendTransitLoad reports the load of the last interval to every node with a
// flow through this relay. A relay with no flows, or no permit, sends nothing.
func (t *Transport) sendTransitLoad(bytes uint64, every time.Duration) {
	policy := t.transitPolicy()
	if policy == nil {
		return
	}
	peers := t.flowPeers()
	if len(peers) == 0 {
		return
	}
	var load int
	if every <= 0 {
		return
	}
	if rate := policy.Limits().Rate; rate > 0 {
		load = int(min(1000, float64(bytes)*1000/(float64(rate)*every.Seconds())))
	} else {
		load = 1000
	}
	raw, _ := json.Marshal(transitLoadBody{Schema: transitLoadSchema, Load: load})
	for _, key := range peers {
		s := t.directSession(key)
		if s == nil || !s.Supports(Observation, KindTransitLoad) {
			continue
		}
		ctx, cancel := context.WithTimeout(t.ctx, reachSendWait)
		err := s.Report(ctx, KindTransitLoad, raw)
		cancel()
		if err != nil {
			logsub.Changed(logsub.SFCP, "transit-load-send/"+hex.EncodeToString(key[:6]), "sfcp: the transit load report to %x was not delivered: %v", key[:4], err)
			continue
		}
		logsub.ClearChanged(logsub.SFCP, "transit-load-send/"+hex.EncodeToString(key[:6]))
	}
}
