// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// A host whose key comes from another node (a read that does not return) is
// answered after the short handshake wait, and a second host is not held up
// behind it. Once the key arrives the next handshake succeeds.
func TestHandshakeNeverWaitsForRemoteKeyAndDoesNotBlockOtherHosts(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace = 150*time.Millisecond, 0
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
	certificateHandshakeWait = time.Second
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

// Right after a start a handshake waits for its host's first load, up to the
// start grace, instead of failing with "being loaded"; a host with no
// certificate fails at once, and once the grace is over the short wait rules.
func TestHandshakeAfterAStartWaitsForTheFirstLoad(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace = 100*time.Millisecond, 3*time.Second
	release := make(chan struct{})
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if host != "example.test" {
			return nil, ErrCertificateWithdrawn
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return file(ctx, host, previous)
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	time.AfterFunc(700*time.Millisecond, func() { close(release) })
	begin := time.Now()
	pairs, err := m.certificateVersions(ctx, "example.test")
	if err != nil || len(pairs) == 0 {
		t.Fatalf("a handshake right after the start failed: %v", err)
	}
	if took := time.Since(begin); took < 500*time.Millisecond || took > 2500*time.Millisecond {
		t.Fatalf("waited %s for a load that took 700ms", took)
	}
	begin = time.Now()
	if _, err := m.certificateVersions(ctx, "other.test"); err == nil || time.Since(begin) > time.Second {
		t.Fatalf("a host with no certificate: %v after %s", err, time.Since(begin))
	}
	// After the grace the short wait rules again.
	certificateStartGrace = 0
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	begin = time.Now()
	if _, err := m.certificateVersions(ctx, "third.test"); !errors.Is(err, ErrCertificatePending) || time.Since(begin) > time.Second {
		t.Fatalf("after the grace: %v after %s", err, time.Since(begin))
	}
}

// A gateway node that has no voter connection for a while after its start
// still answers its first client with the page: the key read is asked again
// until a voter answers, inside the start window.
func TestFirstHandshakeRetriesTheKeyUntilAVoterAnswers(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = 100*time.Millisecond, 5*time.Second, 20*time.Millisecond
	back := time.Now().Add(800 * time.Millisecond)
	var calls int
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		calls++
		if time.Now().Before(back) {
			return nil, ErrNoVoterReachable
		}
		return file(ctx, host, previous)
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	pairs, err := m.certificateVersions(ctx, "example.test")
	if err != nil || len(pairs) == 0 {
		t.Fatalf("the first client after a start got no certificate: %v", err)
	}
	if calls < 3 {
		t.Fatalf("the key was asked %d times", calls)
	}
}

// The same for a leader that goes down while a host's first handshake comes
// in (the node's view of the state cannot be read for a moment), also long
// after the start, inside the handshake's own wait.
func TestFirstHandshakeRetriesWhileTheStateCannotBeRead(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = 2*time.Second, 0, 20*time.Millisecond
	back := time.Now().Add(500 * time.Millisecond)
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if time.Now().Before(back) {
			return nil, ErrNoCurrentState
		}
		return file(ctx, host, previous)
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	if pairs, err := m.certificateVersions(ctx, "example.test"); err != nil || len(pairs) == 0 {
		t.Fatalf("the handshake gave up while the state could not be read: %v", err)
	}
}

// What is not transient is refused at once, in the start window too; and a
// transient failure that never ends stops at the handshake's own time.
func TestWithdrawnIsRefusedAtOnceAndARetryEnds(t *testing.T) {
	m, ctx, _ := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = 300*time.Millisecond, 3*time.Second, 20*time.Millisecond
	var calls int
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		calls++
		return nil, ErrCertificateWithdrawn
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	begin := time.Now()
	if _, err := m.certificateVersions(ctx, "withdrawn.test"); err == nil || time.Since(begin) > time.Second || calls != 1 {
		t.Fatalf("a withdrawn certificate: %v after %s, %d calls", err, time.Since(begin), calls)
	}
	// A failure that is both withdrawn and transient is withdrawn.
	calls = 0
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		calls++
		return nil, errors.Join(ErrNoVoterReachable, ErrCertificateWithdrawn)
	})
	if _, err := m.certificateVersions(ctx, "both.test"); err == nil || calls != 1 {
		t.Fatalf("withdrawn and unreachable: %v, %d calls", err, calls)
	}
	// A voter that never answers ends with the start window, not never.
	certificateStartGrace = 600 * time.Millisecond
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrNoVoterReachable
	})
	begin = time.Now()
	if _, err := m.certificateVersions(ctx, "never.test"); err == nil {
		t.Fatal("a certificate that never loaded was served")
	}
	if took := time.Since(begin); took > 3*time.Second {
		t.Fatalf("the retry did not end: %s", took)
	}
}

// Hosts whose key no voter can hand out wait between their tries without a
// load slot: a fifth host, with a key that is there, loads at once.
func TestWaitingForAVoterHoldsNoLoadSlot(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = 100*time.Millisecond, 3*time.Second, 20*time.Millisecond
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if host == "example.test" {
			return file(ctx, host, previous)
		}
		return nil, ErrNoVoterReachable
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	for _, host := range []string{"a.test", "b.test", "c.test", "d.test"} {
		go func() { _, _ = m.certificateVersions(ctx, host) }()
	}
	time.Sleep(300 * time.Millisecond) // the four loads are in their waits
	begin := time.Now()
	deadline := begin.Add(time.Second)
	for {
		pairs, err := m.certificateVersions(ctx, "example.test")
		if err == nil && len(pairs) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a fifth host waited behind four hosts that wait for a voter: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A load that ends without an answer because no voter was reachable does not
// make the host's next handshake wait out the pause of a final failure.
func TestTransientFailureIsNotPaused(t *testing.T) {
	m, ctx, file := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace, certificateKeyRetry = 100*time.Millisecond, 0, 20*time.Millisecond
	var mu sync.Mutex
	back := false
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		mu.Lock()
		defer mu.Unlock()
		if !back {
			return nil, ErrNoVoterReachable
		}
		return file(ctx, host, previous)
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	if _, err := m.certificateVersions(ctx, "example.test"); err == nil {
		t.Fatal("served without a voter")
	}
	waitCertificateLoads(m) // the first load has ended without an answer
	mu.Lock()
	back = true
	mu.Unlock()
	begin := time.Now()
	pairs, err := m.certificateVersions(ctx, "example.test")
	if err != nil || len(pairs) == 0 {
		t.Fatalf("the next handshake after a transient failure: %v", err)
	}
	if took := time.Since(begin); took >= certificateFailureBackoff {
		t.Fatalf("waited %s", took)
	}
}

// A final failure still pauses the host's handshakes.
func TestFinalFailureStillPauses(t *testing.T) {
	m, ctx, _ := localCertManager(t)
	certificateHandshakeWait, certificateStartGrace = 100*time.Millisecond, 0
	var calls int
	m.SetCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		calls++
		return nil, errors.New("no such certificate")
	})
	m.SetLocalCertificateSource(func(context.Context, string, []CertificateVersion) ([]CertificateVersion, error) {
		return nil, ErrCertificateKeyPending
	})
	_, _ = m.certificateVersions(ctx, "gone.test")
	waitCertificateLoads(m)
	_, _ = m.certificateVersions(ctx, "gone.test")
	if calls != 1 {
		t.Fatalf("a final failure was asked again at once: %d calls", calls)
	}
}
