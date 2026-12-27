// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// waitCertificateLoads returns once no background certificate load runs.
func waitCertificateLoads(m *Manager) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m.certMu.Lock()
		running := len(m.certRechecks)
		m.certMu.Unlock()
		if running == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func localCertManager(t *testing.T) (*Manager, context.Context, CertificateSource) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	// The certificate timings are package values that a test may set. A load
	// started in the background still reads them, so the test ends only after
	// every load is over, and only then are the values put back.
	savedWait, savedGrace, savedRetry := certificateHandshakeWait, certificateStartGrace, certificateKeyRetry
	t.Cleanup(func() {
		cancel()
		waitCertificateLoads(m)
		certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = savedWait, savedGrace, savedRetry
		m.Close()
	})
	cert, _ := ingressCertificate(t)
	return m, ctx, fileCertificateSource(cert)
}

// A node that lags the leader's commit index cannot finish the current-view
// read for minutes; the handshake is still answered from the node's own
// committed state and the current view is rechecked in the background.
func TestLaggingNodeAnswersHandshakeFromLocalCertificate(t *testing.T) {
	m, ctx, file := localCertManager(t)
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		started <- struct{}{}
		select { // the current view: waits for this node to apply up to the barrier
		case <-release:
			return file(ctx, host, previous)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	m.SetLocalCertificateSource(file)
	begin := time.Now()
	pairs, err := m.certificateVersions(ctx, "example.test")
	if err != nil || len(pairs) == 0 {
		t.Fatalf("no certificate from local state: %v", err)
	}
	if took := time.Since(begin); took > 3*time.Second {
		t.Fatalf("handshake waited %s for the current view", took)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the current view was not rechecked in the background")
	}
	// while the recheck is still waiting, more handshakes keep being answered
	for i := 0; i < 3; i++ {
		if pairs, err = m.certificateVersions(ctx, "example.test"); err != nil || len(pairs) == 0 {
			t.Fatalf("handshake %d: %v", i, err)
		}
	}
	close(release)
}

// A host this node does not hold yet is loaded from the current view in the
// background; the handshake waits for it only briefly (certificateHandshakeWait).
func TestHostMissingLocallyWaitsForCurrentView(t *testing.T) {
	m, ctx, file := localCertManager(t)
	m.SetCertificateSource(file)
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateWithdrawn // not in the local committed state
	})
	pairs, err := m.certificateVersions(ctx, "example.test")
	if err != nil || len(pairs) == 0 {
		t.Fatalf("current view not used for a host missing locally: %v", err)
	}
}

// A withdrawal reported by the current view is not undone by the local state
// that has not caught up yet.
func TestWithdrawalFromRecheckIsNotUndoneByLocalState(t *testing.T) {
	m, ctx, file := localCertManager(t)
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateWithdrawn
	})
	m.SetLocalCertificateSource(file)
	if _, err := m.certificateVersions(ctx, "example.test"); err != nil {
		t.Fatal(err) // served from local; the recheck runs in the background
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.certMu.Lock()
		withdrawn := m.certificateCache["example.test"].lastError == "certificate-withdrawn"
		m.certMu.Unlock()
		if withdrawn {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the recheck never recorded the withdrawal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.certMu.Lock()
	state := m.certificateCache["example.test"]
	state.checkedAt = time.Now().UnixMilli() - 2000
	m.certificateCache["example.test"] = state
	m.certMu.Unlock()
	if _, err := m.certificateVersions(ctx, "example.test"); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a withdrawn certificate was served again from local state (err %v)", err)
	}
}

// A backend TLS check (the health path) on a node whose current-view read is
// stuck answers from the node's own state, and keeps answering from what it
// remembers while the refresh runs.
func TestBackendTrustAnswersFromLocalStateWhileCurrentViewIsStuck(t *testing.T) {
	var trust backendTrust
	leaf := []byte("leaf")
	id := sha256.Sum256(leaf)
	release := make(chan struct{})
	trust.source = func(ctx context.Context, host string) ([][32]byte, error) {
		select {
		case <-release:
			return [][32]byte{id}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	trust.local = func(context.Context, string) ([][32]byte, error) { return [][32]byte{id}, nil }
	backendTrustWait = 100 * time.Millisecond
	defer func() { backendTrustWait = 2 * time.Second }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	begin := time.Now()
	for i := 0; i < 3; i++ {
		if err := trust.verify(ctx, "backend.test", leaf); err != nil {
			t.Fatalf("handshake %d: %v", i, err)
		}
	}
	if time.Since(begin) > 3*time.Second {
		t.Fatal("the backend check waited for the current view")
	}
	// the stuck background refresh is one per host, not one per handshake
	trust.mu.Lock()
	running := len(trust.refreshing)
	trust.mu.Unlock()
	if running > 1 {
		t.Fatalf("%d background refreshes for one host", running)
	}
	// a remembered host whose refresh is stuck still answers after the short wait
	trust.mu.Lock()
	state := trust.hosts["backend.test"]
	state.checkedAt = time.Time{}
	trust.hosts["backend.test"] = state
	trust.mu.Unlock()
	if err := trust.verify(ctx, "backend.test", leaf); err != nil {
		t.Fatalf("remembered set refused while the current view is stuck: %v", err)
	}
	// a certificate the node does not link locally still waits for the current view
	if err := trust.verify(ctx, "backend.test", []byte("another")); err == nil {
		t.Fatal("an unlinked leaf was accepted")
	}
	close(release)
}
