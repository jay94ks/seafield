// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// lab 2026-12-06 13:19 KST: a TLS client that arrived before the first
// tree waited 13s in the handshake, and when the tree opened its
// connection was closed: the wait had used up the handshake deadline
// (ReadHeaderTimeout). The rest of the handshake now gets its own.
func TestHandshakeLongerThanItsDeadlineWaitsForTheTree(t *testing.T) {
	saved := gatewayHandshakeTimeout
	gatewayHandshakeTimeout = 400 * time.Millisecond
	defer func() { gatewayHandshakeTimeout = saved }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, dial := admitFixture(t, ctx, m, []Route{{ID: "root", Host: "example.test", Prefix: "/", Service: "api"}})
	// As right after a restart: no open tree yet.
	m.CloseTree()
	m.treeReadyMu.Lock()
	m.treeReadyCh = make(chan struct{})
	m.treeReadyMu.Unlock()
	m.openedAt = time.Now()
	done := make(chan error, 1)
	go func() { done <- dial("example.test") }()
	time.Sleep(3 * gatewayHandshakeTimeout)
	m.OpenTree()
	if err := <-done; err != nil {
		t.Fatal("handshake that waited for the tree failed", err)
	}
}

// lab 2026-12-06 14:29 KST: after a restart the first key read of a
// non-voter waits for a voter (17s, 26s), longer than the handshake
// deadline; the client lost the connection the moment the key arrived.
func TestHandshakeLongerThanItsDeadlineWaitsForTheKey(t *testing.T) {
	saved := gatewayHandshakeTimeout
	gatewayHandshakeTimeout = 400 * time.Millisecond
	defer func() { gatewayHandshakeTimeout = saved }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, dial := admitFixture(t, ctx, m, []Route{{ID: "root", Host: "example.test", Prefix: "/", Service: "api"}})
	m.certMu.Lock()
	source := m.certificateSource
	m.certMu.Unlock()
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		time.Sleep(3 * gatewayHandshakeTimeout) // the voter is not back yet
		return source(ctx, host, previous)
	})
	if err := dial("example.test"); err != nil {
		t.Fatal("handshake that waited for its key failed", err)
	}
}

// A key read that cannot finish (no voter reachable) ends at
// certificateLoadWait instead of holding the load lock, and the next
// handshake for another host is not stuck behind it.
func TestCertificateLoadIsBounded(t *testing.T) {
	saved := certificateLoadWait
	certificateLoadWait = 200 * time.Millisecond
	defer func() { certificateLoadWait = saved }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		<-ctx.Done() // the voter never answers
		return nil, ctx.Err()
	})
	started := time.Now()
	if _, err := m.certificateVersions(ctx, "stuck.test"); err == nil {
		t.Fatal("a load that never finished returned a certificate")
	}
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatal("certificate load not bounded:", waited)
	}
}
