// SPDX-License-Identifier: Apache-2.0

// Package wait is sfcd's one way to wait for something to change
// (devel/design/event-wait.md). A Hub carries the wake sources (Raft books,
// leader, server contact, engine events, SFCP topics, kernel events, explicit
// wakes); a Sub is one subscription to some of them; Until waits for a
// condition without polling; Loop runs ordered steps that each say why they
// run again.
//
// A wake only says "look again" (W1): whoever wakes reads the current state
// and decides. Wakes coalesce and senders never block (W4).
package wait

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kind is a wake source.
type Kind string

const (
	// Books: a Raft book's root revision changed. Keys are book keys; a key
	// ending in "/" is a prefix and wakes on any object under it (books
	// stored one record per key, module-event-loop.md E3).
	Books Kind = "books"
	// Leader: the Raft leader or term changed.
	Leader Kind = "leader"
	// Contact: a server's session came or went (liveness). Keys are
	// server IDs; none means any server.
	Contact Kind = "contact"
	// Engine: a numbered engine event (purpose 32). Keys are event types
	// ("container", "network", ...); none means any.
	Engine Kind = "engine"
	// Topic: an SFCP topic message or Available notice. Keys are topic
	// patterns as the subscriber registered them.
	Topic Kind = "topic"
	// Native: a kernel change (netlink, nft, udev, mount). Keys are the
	// groups ("link", "addr", "route", "nft", "disk", "mount").
	Native Kind = "native"
	// Wake: an explicit wake from another part of the same process. Keys
	// are names.
	Wake Kind = "wake"
)

// Source is one wake source with the keys a subscriber cares about. No keys
// means every key of that kind.
type Source struct {
	Kind Kind
	Keys []string
}

// On is shorthand for a Source.
func On(kind Kind, keys ...string) Source { return Source{Kind: kind, Keys: keys} }

func (s Source) matches(kind Kind, keys []string) (string, bool) {
	if s.Kind != kind {
		return "", false
	}
	if len(s.Keys) == 0 {
		if len(keys) == 0 {
			return string(kind), true
		}
		return string(kind) + ":" + keys[0], true
	}
	if len(keys) == 0 {
		// A wake for the whole kind (a rebuild, W6) reaches every key.
		return string(kind), true
	}
	for _, k := range keys {
		if slices.Contains(s.Keys, k) {
			return string(kind) + ":" + k, true
		}
	}
	return "", false
}

// Hub fans wakes out to subscriptions. One per sfcd process.
type Hub struct {
	mu   sync.Mutex
	subs map[*Sub]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[*Sub]struct{}{}} }

// Sub is one subscription. C holds at most one pending wake.
type Sub struct {
	C    <-chan struct{}
	c    chan struct{}
	hub  *Hub
	name string
	on   []Source

	mu      sync.Mutex
	reasons map[string]struct{}
	wakes   uint64
	last    time.Time
}

// Watch subscribes to the sources. A nil hub gives a Sub that never wakes,
// so callers can run without one in tests.
func (h *Hub) Watch(name string, on ...Source) *Sub {
	return h.watch(name, make(chan struct{}, 1), on)
}

// watchInto shares one wake channel among several subscriptions (Loop).
func (h *Hub) watch(name string, c chan struct{}, on []Source) *Sub {
	s := &Sub{C: c, c: c, hub: h, name: name, on: slices.Clone(on), reasons: map[string]struct{}{}}
	if h != nil {
		h.mu.Lock()
		h.subs[s] = struct{}{}
		h.mu.Unlock()
	}
	return s
}

// Close ends the subscription.
func (s *Sub) Close() {
	if s.hub == nil {
		return
	}
	s.hub.mu.Lock()
	delete(s.hub.subs, s)
	s.hub.mu.Unlock()
}

// Reasons returns and clears the wake reasons gathered since the last call,
// sorted (for diagnostics and the step that woke).
func (s *Sub) Reasons() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.reasons))
	for r := range s.reasons {
		out = append(out, r)
	}
	clear(s.reasons)
	sort.Strings(out)
	return out
}

// pending reports whether a wake reason is waiting, without clearing it.
func (s *Sub) pending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reasons) != 0
}

func (s *Sub) wake(reason string, now time.Time) {
	s.mu.Lock()
	s.reasons[reason] = struct{}{}
	s.wakes++
	s.last = now
	s.mu.Unlock()
	select {
	case s.c <- struct{}{}:
	default:
	}
}

// Notify wakes every subscription that listens to kind and one of keys.
// No keys wakes every subscription of that kind (a rebuild after a gap or a
// restart, W6). It never blocks.
func (h *Hub) Notify(kind Kind, keys ...string) {
	if h == nil {
		return
	}
	now := time.Now()
	h.mu.Lock()
	subs := make([]*Sub, 0, len(h.subs))
	for s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.Unlock()
	for _, s := range subs {
		for _, src := range s.on {
			if reason, ok := src.matches(kind, keys); ok {
				s.wake(reason, now)
				break
			}
		}
	}
}

// SubStatus is one subscription as diagnostics show it (W8).
type SubStatus struct {
	Name    string    `json:"name"`
	On      []string  `json:"on"`
	Wakes   uint64    `json:"wakes"`
	LastAt  time.Time `json:"lastAt,omitzero"`
	Pending bool      `json:"pending,omitempty"`
}

// Status lists the subscriptions, by name.
func (h *Hub) Status() []SubStatus {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	subs := make([]*Sub, 0, len(h.subs))
	for s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.Unlock()
	out := make([]SubStatus, 0, len(subs))
	for _, s := range subs {
		on := make([]string, 0, len(s.on))
		for _, src := range s.on {
			on = append(on, string(src.Kind)+keysText(src.Keys))
		}
		s.mu.Lock()
		out = append(out, SubStatus{Name: s.name, On: on, Wakes: s.wakes, LastAt: s.last, Pending: len(s.reasons) != 0})
		s.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func keysText(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	return ":" + strings.Join(keys, ",")
}
