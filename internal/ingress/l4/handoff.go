// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
)

// ApplyHandoff makes the running handoff services exactly specs (each with
// Handoff set): the services of connections the node accepted itself, such
// as TLS passthrough, where the server name picks the service. The rules are
// Apply's: a service that stays takes the new sources, limits and backends
// for the next connections and a removed one closes its connections.
func (m *Manager) ApplyHandoff(specs []TCP) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("the l4 manager is closed")
	}
	var errs []error
	want := make(map[string]TCP, len(specs))
	for _, t := range specs {
		t.Handoff = true
		if err := t.validate(); err != nil {
			errs = append(errs, fmt.Errorf("l4 %q: %w", t.Key, err))
			continue
		}
		if _, dup := want[t.Key]; dup {
			errs = append(errs, fmt.Errorf("l4 %q: listed twice", t.Key))
			continue
		}
		want[t.Key] = t
	}
	for key, s := range m.hands {
		if _, ok := want[key]; !ok {
			s.stop()
			delete(m.hands, key)
		}
	}
	for _, key := range slices.Sorted(mapKeys(want)) {
		t := want[key]
		if s, ok := m.hands[key]; ok {
			s.spec.Store(&t)
			clearLogs(key)
			continue
		}
		m.hands[key] = m.startHandoff(t)
	}
	return errors.Join(errs...)
}

func (m *Manager) startHandoff(t TCP) *service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &service{m: m, key: t.Key, ctx: ctx, perClient: map[netip.Addr]int{}, conns: map[net.Conn]struct{}{}}
	s.spec.Store(&t)
	s.stop = func() {
		// Under mu, so a Handoff that checked the context is counted in wg
		// before Wait looks.
		s.mu.Lock()
		cancel()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
		clearLogs(s.key)
	}
	return s
}

// Handoff serves c, an accepted client connection, as service key and
// returns when it ends. It reports false when the node has no such service
// (c is untouched, the caller decides); true means c was served or refused
// and is closed.
func (m *Manager) Handoff(key string, c net.Conn) bool {
	m.mu.Lock()
	s, ok := m.hands[key]
	m.mu.Unlock()
	if !ok {
		return false
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	s.serve(c)
	return true
}

// HandoffStats is the counters of handoff service key.
func (m *Manager) HandoffStats(key string) (Stats, bool) {
	m.mu.Lock()
	s, ok := m.hands[key]
	m.mu.Unlock()
	if !ok {
		return Stats{}, false
	}
	return s.stats(), true
}
