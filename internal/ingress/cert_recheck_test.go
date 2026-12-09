// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Lab 2026-12-08 (x8app redeploys): a host's certificate is rechecked a
// second after its last check, and the recheck waits for the leader's
// current view. On vps1 during a deploy that took seconds, and every new
// TLS handshake waited behind it: twelve 10s hangs that never reached the
// proxy. A recently checked pair now keeps serving while the recheck runs,
// and a withdrawal still lands once the recheck ends.
func TestHandshakeDoesNotWaitForCertificateRecheck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, dial := admitFixture(t, ctx, m, []Route{{ID: "root", Host: "example.test", Prefix: "/", Service: "api"}})
	if err := dial("example.test"); err != nil {
		t.Fatal("first handshake", err)
	}
	m.certMu.Lock()
	source := m.certificateSource
	m.certMu.Unlock()
	release := make(chan error)
	started := make(chan struct{}, 8)
	m.certMu.Lock()
	m.certificateSource = func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		started <- struct{}{}
		select {
		case err := <-release: // the leader's view is slow to come
			if err != nil {
				return nil, err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return source(ctx, host, previous)
	}
	m.certMu.Unlock()
	time.Sleep(1100 * time.Millisecond) // past the one-second check
	for n := range 3 {
		at := time.Now()
		if err := dial("example.test"); err != nil {
			t.Fatal("handshake during the recheck", n, err)
		}
		if waited := time.Since(at); waited > 2*time.Second {
			t.Fatal("handshake waited for the recheck", waited)
		}
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no background recheck started")
	}
	select {
	case <-started:
		t.Fatal("a second recheck started while one runs")
	default:
	}
	// The recheck learns the certificate was withdrawn: later handshakes
	// no longer get it.
	release <- ErrCertificateWithdrawn
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := m.certificateVersions(ctx, "example.test"); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("withdrawn certificate still served after its recheck")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var withdrawn bool
	m.certMu.Lock()
	withdrawn = len(m.certificateCache["example.test"].pairs) == 0
	m.certMu.Unlock()
	if !withdrawn {
		t.Fatal("withdrawal not recorded")
	}
}
