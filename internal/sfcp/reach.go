// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// The reach table (next-version/relay-0.2.md 2). Each member tells the members
// it has a direct session with which members it has a direct session with, as
// a report (KindReachReport) when that set changes and never on a timer. A
// node that cannot reach a member directly picks a relay from what its direct
// peers reported: a member it reaches that reaches the target. Everything is
// live memory; nothing is written to Raft.

const (
	reachSchema = 1
	// maxReachKeys bounds one report and so the table of one sender.
	maxReachKeys    = 2048
	reachSendWait   = 5 * time.Second
	reachDebounce   = 50 * time.Millisecond
	reachRetryAfter = 5 * time.Second
)

type reachBody struct {
	Schema int
	Keys   []string
}

type heardReach struct {
	session *Session
	keys    map[Identity]struct{}
}

type sentReach struct {
	session *Session
	digest  [32]byte
}

type reachState struct {
	mu      sync.Mutex
	heard   map[Identity]heardReach
	sent    map[Identity]sentReach
	wake    chan struct{}
	running bool
	// retrying holds the peers whose direct path a loop retries.
	retrying  map[Identity]bool
	onTransit map[Identity]bool // peers whose last dial went through a relay
	// sends counts the reach reports this node sent.
	sends atomic.Uint64
	// cleanups counts the session-end callbacks registered for heard reaches.
	cleanups atomic.Uint64
}

// wakeReach asks the reach loop to look again: a direct session came or
// went. It never blocks and does nothing while transit is off.
func (t *Transport) wakeReach() {
	t.reach.mu.Lock()
	ch := t.reach.wake
	t.reach.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// startReach starts the loop that sends this node's reach when it changes.
func (t *Transport) startReach() {
	if t.ctx == nil { // not made by NewTransport: nothing to run the loop on
		return
	}
	t.reach.mu.Lock()
	if t.reach.running {
		t.reach.mu.Unlock()
		return
	}
	t.reach.running = true
	t.reach.wake = make(chan struct{}, 1)
	t.reach.sent = map[Identity]sentReach{}
	wake := t.reach.wake
	t.reach.mu.Unlock()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer t.wg.Done()
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-wake:
			}
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(reachDebounce):
			}
			if !t.sendReach() {
				time.AfterFunc(reachRetryAfter, t.wakeReach)
			}
		}
	}()
}

// isMember says whether the peer of s is a member now. The session's own
// copy of the peer is what the handshake saw, and a session admitted before
// the membership named the peer would still say no.
func (t *Transport) isMember(s *Session) bool {
	if s.peer.Member {
		return true
	}
	p, ok := t.lookup(s.peer.Key)
	return ok && p.Member
}

// ownReach is the sorted keys of the members this node has a live direct
// session with.
func (t *Transport) ownReach() []Identity {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Identity
	for key, p := range t.peers {
		for s := range p.sessions {
			if s.live() && s.via == "" && t.isMember(s) {
				out = append(out, key)
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b Identity) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// sendReach tells each direct member the current set when it differs from
// what that session last got. It reports false when a send failed.
func (t *Transport) sendReach() bool {
	own := t.ownReach()
	body := reachBody{Schema: reachSchema}
	for i, k := range own {
		if i >= maxReachKeys {
			break
		}
		body.Keys = append(body.Keys, hex.EncodeToString(k[:]))
	}
	raw, _ := json.Marshal(body)
	digest := sha256.Sum256(raw)
	ok := true
	for _, key := range own {
		s := t.directSession(key)
		if s == nil || !s.Supports(Observation, KindReachReport) {
			continue
		}
		t.reach.mu.Lock()
		last, had := t.reach.sent[key]
		t.reach.mu.Unlock()
		if had && last.session == s && last.digest == digest {
			continue
		}
		ctx, cancel := context.WithTimeout(t.ctx, reachSendWait)
		err := s.Report(ctx, KindReachReport, raw)
		cancel()
		if err != nil {
			logsub.Changed(logsub.SFCP, "reach-send/"+hex.EncodeToString(key[:6]), "sfcp: the reach report to %x was not delivered: %v", key[:4], err)
			ok = false
			continue
		}
		logsub.ClearChanged(logsub.SFCP, "reach-send/"+hex.EncodeToString(key[:6]))
		t.reach.sends.Add(1)
		t.reach.mu.Lock()
		t.reach.sent[key] = sentReach{s, digest}
		t.reach.mu.Unlock()
	}
	// A peer that is no longer direct is forgotten, so its next session is
	// told again.
	t.reach.mu.Lock()
	for key := range t.reach.sent {
		if !slices.Contains(own, key) {
			delete(t.reach.sent, key)
		}
	}
	t.reach.mu.Unlock()
	return ok
}

// AcceptReach takes one reach report from s (the application's report
// handler calls it for KindReachReport).
func (t *Transport) AcceptReach(s *Session, b []byte) error {
	// The report is kept whether or not this node's policy is set yet: the
	// sender says it once per change, so a report that arrives before the
	// policy would be lost for good. Nothing is used until a policy exists.
	if s == nil || !t.isMember(s) || s.via != "" {
		if s != nil {
			logsub.Changed(logsub.SFCP, "reach-accept/"+hex.EncodeToString(s.peer.Key[:6]), "sfcp: a reach report of %x is refused: the sender is not a member with a direct session", s.peer.Key[:4])
		}
		return ErrAdmission
	}
	var body reachBody
	if err := json.Unmarshal(b, &body); err != nil || body.Schema != reachSchema || len(body.Keys) > maxReachKeys {
		return ErrFrame
	}
	keys := make(map[Identity]struct{}, len(body.Keys))
	for _, h := range body.Keys {
		raw, err := hex.DecodeString(h)
		if err != nil || len(raw) != 32 {
			return ErrFrame
		}
		keys[Identity(raw)] = struct{}{}
	}
	from := s.peer.Key
	t.reach.mu.Lock()
	if t.reach.heard == nil {
		t.reach.heard = map[Identity]heardReach{}
	}
	// One cleanup per session: later reports of the same session only replace
	// the keys, so callbacks do not pile up while the session lives.
	first := t.reach.heard[from].session != s
	t.reach.heard[from] = heardReach{s, keys}
	t.reach.mu.Unlock()
	if !first {
		return nil
	}
	t.reach.cleanups.Add(1)
	context.AfterFunc(s.conn.Context(), func() {
		t.reach.mu.Lock()
		if h, ok := t.reach.heard[from]; ok && h.session == s {
			delete(t.reach.heard, from)
		}
		t.reach.mu.Unlock()
	})
	return nil
}

// ReachOf is the members from reported it reaches directly, sorted; nil
// when it reported none or its session ended.
func (t *Transport) ReachOf(from Identity) []Identity {
	t.reach.mu.Lock()
	defer t.reach.mu.Unlock()
	h, ok := t.reach.heard[from]
	if !ok || !h.session.live() {
		return nil
	}
	out := make([]Identity, 0, len(h.keys))
	for k := range h.keys {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b Identity) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// relayCandidates are the members this node can use as the relay to target:
// a member it has a direct, transit-capable session with that reported
// reaching target, and that this node's policy accepts as the relay for it.
// Sorted by key, so the choice is stable.
func (t *Transport) relayCandidates(target Identity) []Peer {
	policy := t.transitPolicy()
	if policy == nil {
		return nil
	}
	self := t.LocalKey()
	t.reach.mu.Lock()
	var vias []Identity
	for via, h := range t.reach.heard {
		if via == target || via == self || !h.session.live() {
			continue
		}
		if _, reaches := h.keys[target]; reaches {
			vias = append(vias, via)
		}
	}
	t.reach.mu.Unlock()
	slices.SortFunc(vias, func(a, b Identity) int { return bytes.Compare(a[:], b[:]) })
	var out []Peer
	for _, via := range vias {
		if t.TransitStatus(via) != TransitUsable || !policy.Accept(target, via) {
			continue
		}
		if p, ok := t.lookupFor(via, Handshake); ok {
			out = append(out, p)
		}
	}
	return out
}

var errNoRelay = errors.New("sfcp: no relay reaches the member")

type directOnlyKey struct{}

// transitRetry is how long a node on a transit session waits before it tries
// the direct path again, doubling to transitRetryMax.
var (
	transitRetry    = 5 * time.Second
	transitRetryMax = time.Minute
)

// dialFallback is the answer to a failed direct dial: when the failure is
// the path (the member did not answer), use a relay that reaches it, and keep
// trying the direct path in the background. The direct error is the one
// returned when no relay works.
func (t *Transport) dialFallback(ctx context.Context, peer Peer, direct error) (*Session, error) {
	var unreachable *PeerUnreachableError
	if !errors.As(direct, &unreachable) || t.transitPolicy() == nil || ctx.Err() != nil || ctx.Value(directOnlyKey{}) != nil {
		return nil, direct
	}
	candidates := t.relayCandidates(peer.Key)
	if len(candidates) == 0 {
		t.noteTransit(peer.Key, TransitNoRoute)
		return nil, direct
	}
	ctx = context.WithValue(ctx, controlDialKey{}, true)
	for _, via := range candidates {
		s, err := t.DialVia(ctx, peer, via)
		if err != nil {
			continue
		}
		logsub.Changed(logsub.SFCP, "transit-path/"+hex.EncodeToString(peer.Key[:6]),
			"sfcp: the direct path to %x failed, using the relay %x", peer.Key[:4], via.Key[:4])
		t.reach.mu.Lock()
		if t.reach.onTransit == nil {
			t.reach.onTransit = map[Identity]bool{}
		}
		t.reach.onTransit[peer.Key] = true
		t.reach.mu.Unlock()
		t.retryDirect(peer)
		return s, nil
	}
	return nil, direct
}

// directRestored logs, once per change, that the direct path to peer is used
// again after a transit one.
func (t *Transport) directRestored(peer Peer, s *Session) {
	if s == nil || s.via != "" {
		return
	}
	t.reach.mu.Lock()
	was := t.reach.onTransit[peer.Key]
	delete(t.reach.onTransit, peer.Key)
	t.reach.mu.Unlock()
	if was {
		logsub.ClearChanged(logsub.SFCP, "transit-path/"+hex.EncodeToString(peer.Key[:6]))
		logsub.Infof(logsub.SFCP, "sfcp: the direct path to %x is back", peer.Key[:4])
	}
}

// retryDirect tries the direct path to peer again, with growing waits, while
// its channel is a transit session; one loop per peer.
func (t *Transport) retryDirect(peer Peer) {
	t.reach.mu.Lock()
	if t.reach.retrying == nil {
		t.reach.retrying = map[Identity]bool{}
	}
	if t.reach.retrying[peer.Key] {
		t.reach.mu.Unlock()
		return
	}
	t.reach.retrying[peer.Key] = true
	t.reach.mu.Unlock()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer t.wg.Done()
		defer func() {
			t.reach.mu.Lock()
			delete(t.reach.retrying, peer.Key)
			t.reach.mu.Unlock()
		}()
		wait := transitRetry
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(wait):
			}
			t.mu.Lock()
			ch := t.channelOf(peer.Key)
			t.mu.Unlock()
			if !ch.live() || ch.via == "" || t.transitPolicy() == nil {
				return
			}
			current, ok := t.lookupFor(peer.Key, Handshake)
			if !ok {
				return
			}
			ctx, cancel := context.WithTimeout(context.WithValue(t.ctx, directOnlyKey{}, true), 10*time.Second)
			s, err := t.dialPath(ctx, current, nil)
			cancel()
			if err == nil && s.live() && s.via == "" {
				t.directRestored(current, s)
				return
			}
			wait = min(wait*2, transitRetryMax)
		}
	}()
}
