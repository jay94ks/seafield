// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A check of a generation that never answered is made again while its node
// still denies it and passes once the node has caught up. A generation that
// answered before and is denied now fails its check at once.
func TestGrantCheckOfANewGenerationWaitsForItsNode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	granted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "granted") }))
	defer granted.Close()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: strings.TrimPrefix(granted.URL, "http://")}
	m, _ := startGrantAppAt(t, ctx, deps, granted.URL, "grant/app-g#1.0", true)
	m.mu.Lock()
	i := m.instances["grant/app-g#1.0"]
	m.mu.Unlock()
	i.mu.Lock()
	spec := i.record.Spec
	i.mu.Unlock()
	b := spec.Services[0].Backends[0]
	b.Generation = 2
	// The transport's open connections would answer for the dial.
	i.transport.plain.CloseIdleConnections()
	deny := func() {
		deps.first.Store(0)
		deps.behind = time.Second
	}
	deny()
	started := time.Now()
	if healthy, known := i.probeBackend(spec, b); !healthy || !known || time.Since(started) < time.Second {
		t.Fatal("new generation:", healthy, known, time.Since(started))
	}
	i.transport.plain.CloseIdleConnections()
	deny()
	started = time.Now()
	if healthy, _ := i.probeBackend(spec, b); healthy || time.Since(started) > 500*time.Millisecond {
		t.Fatal("withdrawn permit:", healthy, time.Since(started))
	}
}

// The window is for a generation that never answered: one that did, and is
// denied now, lost its permit and is held against it at once. A generation
// that stays denied counts as failed when the window is over.
func TestGrantDenialWindow(t *testing.T) {
	i := &instance{}
	now := time.Now()
	denied := &GrantError{Code: grantDenied}
	if left := i.grantDenial("b", 1, denied, now); left != grantNewWindow || !i.grantUnsettled("b", 1, now) {
		t.Fatal("a new generation:", left)
	}
	if left := i.grantDenial("b", 1, denied, now.Add(grantNewWindow)); left != 0 || i.grantUnsettled("b", 1, now.Add(grantNewWindow)) {
		t.Fatal("after the window:", left)
	}
	i.grantAnswered("b", 2)
	if left := i.grantDenial("b", 2, denied, now); left != 0 || i.grantUnsettled("b", 2, now) {
		t.Fatal("a withdrawn permit:", left)
	}
	if left := i.grantDenial("b", 3, &GrantError{Code: "dial-failed"}, now); left != 0 {
		t.Fatal("another refusal:", left)
	}
	i.forgetGrants(map[string]bool{grantSeenKey("b", 2): true})
	if len(i.grantSeen) != 1 {
		t.Fatal(i.grantSeen)
	}
}
