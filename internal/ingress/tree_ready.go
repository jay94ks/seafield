// SPDX-License-Identifier: Apache-2.0
package ingress

import (
	"context"
	"time"
)

// treeReadyWait bounds, from Open, how long a connection that arrives
// before the first tree is installed and open waits for it. A restarted
// sfcd keeps its listening sockets (internal/fdstore), so connections queue
// while it starts; they wait here instead of failing the TLS handshake or
// getting 404/503 for the seconds until the tree is in. Past the bound the
// request gets today's answer. The bound counts from Open, not per
// request: a node whose tree never comes (out of touch with the cluster at
// start) waits once, not on every request. Only the first readiness waits:
// a node that closes the gate later to catch up answers 503 at once.
var treeReadyWait = 20 * time.Second

// treeReady is closed once a tree has been installed and the gate opened
// for the first time.
func (m *Manager) treeReady() chan struct{} {
	m.treeReadyMu.Lock()
	defer m.treeReadyMu.Unlock()
	if m.treeReadyCh == nil {
		m.treeReadyCh = make(chan struct{})
	}
	return m.treeReadyCh
}

// markTreeReady closes treeReady when a tree is installed and open.
func (m *Manager) markTreeReady() {
	if m.tree.Load() == nil || !m.treeOpen.Load() {
		return
	}
	ch := m.treeReady()
	m.treeReadyMu.Lock()
	defer m.treeReadyMu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// waitTreeReady waits, until treeReadyWait after Open or until ctx ends,
// for the first installed and open tree. It reports whether the tree is
// ready.
func (m *Manager) waitTreeReady(ctx context.Context) bool {
	ch := m.treeReady()
	select {
	case <-ch:
		return true
	default:
	}
	if ctx == nil {
		ctx = context.Background()
	}
	left := time.Until(m.openedAt.Add(treeReadyWait))
	if left <= 0 {
		return false
	}
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	return false
}
