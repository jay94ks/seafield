// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A host whose key comes from another node (a read that does not return) is
// answered after the short handshake wait, and a second host is not held up
// behind it. Once the key arrives the next handshake succeeds.
func TestHandshakeNeverWaitsForRemoteKeyAndDoesNotBlockOtherHosts(t *testing.T) {
	m, ctx, file := localCertManager(t)
	saved := certificateHandshakeWait
	certificateHandshakeWait = 150 * time.Millisecond
	defer func() { certificateHandshakeWait = saved }()
	release := make(chan struct{})
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if host == "example.test" {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return file(ctx, host, previous)
		}
		return nil, ErrCertificateWithdrawn // another host answers at once
	})
	// no local state for either host
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	begin := time.Now()
	if _, err := m.certificateVersions(ctx, "example.test"); !errors.Is(err, ErrCertificatePending) {
		t.Fatalf("slow host: %v", err)
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Fatalf("handshake waited %s", took)
	}
	begin = time.Now()
	if _, err := m.certificateVersions(ctx, "other.test"); err == nil {
		t.Fatal("a host without a certificate was served")
	}
	if took := time.Since(begin); took > time.Second {
		t.Fatalf("other host waited %s behind the slow one", took)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if pairs, err := m.certificateVersions(ctx, "example.test"); err == nil && len(pairs) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slow host never loaded in the background")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A failed load is tried again only after the backoff, and its cause is
// logged once.
func TestFailedCertificateLoadBacksOffAndLogsOnce(t *testing.T) {
	m, ctx, _ := localCertManager(t)
	saved := certificateHandshakeWait
	certificateHandshakeWait = time.Second
	defer func() { certificateHandshakeWait = saved }()
	calls := 0
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		calls++
		return nil, errors.New("no voter answered")
	})
	for i := 0; i < 5; i++ {
		if _, err := m.certificateVersions(ctx, "example.test"); err == nil {
			t.Fatal("a failed load served a certificate")
		}
	}
	if calls != 1 {
		t.Fatalf("source called %d times inside the backoff", calls)
	}
	m.certMu.Lock()
	logged := m.certificateCache["example.test"].logged
	m.certMu.Unlock()
	if logged != "no voter answered" {
		t.Fatalf("cause not recorded as logged: %q", logged)
	}
}
