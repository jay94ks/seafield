// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// CertificateVersion is a node-private adapter result. Never serialize this
// type into a journal, observation or shared management result.
type CertificateVersion struct {
	Digest [32]byte
	// Fingerprint is the store certificate ID (leaf DER SHA-256).
	Fingerprint [32]byte
	NotAfter    int64
	Certificate tls.Certificate
}

func (CertificateVersion) MarshalJSON() ([]byte, error) {
	return nil, errors.New("private ingress certificate material")
}
func (CertificateVersion) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[private ingress certificate]")
}

// ErrCertificateWithdrawn means a current authoritative snapshot has no
// permitted selection. It fences cached keys; transport/load failure does not.
var ErrCertificateWithdrawn = errors.New("certificate selection withdrawn")

// CertificateSource returns the store certificates linked to one SNI host
// (every key algorithm), reusing previous pairs whose material is unchanged.
type CertificateSource func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error)
type CertificateObservation struct {
	Host string
	// Fingerprint is the store certificate ID.
	Fingerprint [32]byte
	// Family is the key family of the loaded pair: ecdsa or rsa.
	Family   string `json:",omitempty"`
	NotAfter int64
	LoadedAt int64
	Error    string `json:",omitempty"`
}
type certificateState struct {
	// logged is the last load failure written to the log (once per cause).
	logged    string
	pairs     []CertificateVersion
	loadedAt  int64
	lastError string
	checkedAt int64
	public    []CertificateObservation
}

// SetLocalCertificateSource sets where a certificate is read from this node's
// own committed state, without waiting for the leader's current view. A node
// that restarted and lags the leader answers a handshake from it while the
// current view is rechecked in the background.
func (m *Manager) SetLocalCertificateSource(source CertificateSource) {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	m.certificateLocalSource = source
}

func (m *Manager) SetCertificateSource(source CertificateSource) {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	m.certificateSource = source
	for key, state := range m.certificateCache {
		state.checkedAt = 0
		m.certificateCache[key] = state
	}
}
func (m *Manager) expireCertificateCache() {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	now := time.Now().Unix()
	for key, state := range m.certificateCache {
		valid := state.pairs[:0]
		for _, pair := range state.pairs {
			if now < pair.NotAfter {
				valid = append(valid, pair)
			}
		}
		clear(state.pairs[len(valid):])
		state.pairs = valid
		m.certificateCache[key] = state
	}
}

// pruneCertificates drops the cached key pairs of names this node no
// longer serves (X8 step 8: a gateway taken out of a host's Placement
// kept its key in memory until expiry). A name served again loads anew
// through the Placement-checked key read.
func (m *Manager) pruneCertificates(serves func(string) bool) {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	for key, state := range m.certificateCache {
		if !serves(key) {
			clear(state.pairs)
			delete(m.certificateCache, key)
		}
	}
}

func (m *Manager) cachedCertificateVersions(key string) ([]CertificateVersion, bool) {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	prior := m.certificateCache[key]
	now := time.Now()
	if prior.checkedAt == 0 || now.UnixMilli() < prior.checkedAt || now.UnixMilli()-prior.checkedAt >= 1000 {
		return nil, false
	}
	if prior.lastError == "certificate-load-pending" && len(prior.pairs) == 0 {
		return nil, false // no voter answered: ask again, do not repeat "missing"
	}
	for _, pair := range prior.pairs {
		if now.Unix() >= pair.NotAfter {
			return nil, false
		}
	}
	return append([]CertificateVersion(nil), prior.pairs...), true
}

// certificateLoadWait bounds one certificate load: after a restart a
// non-voter's key read waits for a voter until the mesh is back.
var certificateLoadWait = 30 * time.Second

func (m *Manager) certificateVersions(ctx context.Context, name string) ([]CertificateVersion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, errors.New("certificate missing: no server name")
	}
	key := name
	if pairs, hit := m.cachedCertificateVersions(key); hit {
		if len(pairs) == 0 {
			return nil, errors.New("certificate missing or expired")
		}
		return pairs, nil
	}
	// A pair checked within certificateStaleServe keeps serving while
	// its recheck runs in the background. The recheck reads the leader's
	// current view and waits for this node to apply up to it; on a
	// non-voter during a deploy's Raft burst that took seconds, and every
	// handshake waited behind it (lab 2026-12-08, x8app: twelve 10s hangs
	// that never reached the proxy). A withdrawal still lands at the
	// recheck's end.
	if pairs, ok := m.staleCertificateVersions(key); ok {
		m.recheckCertificate(key, name)
		return pairs, nil
	}
	// After a restart nothing is cached and the current view waits for this
	// node to apply up to the leader's commit index: minutes on a lagging
	// node, during which no ClientHello is answered. A
	// certificate this node already holds in its own committed state serves
	// now and is rechecked against the current view in the background; a
	// withdrawal still lands when the recheck ends. Only a host missing
	// locally waits for the current view.
	if pairs, ok := m.localCertificateVersions(ctx, key, name); ok {
		m.recheckCertificate(key, name)
		return pairs, nil
	}
	// Nothing is held for the host. A handshake never waits for a key that
	// comes from another node (a voter, a leader barrier): the load runs in
	// the background, once per host, and this handshake waits for it only a
	// short while, so the first visitor usually succeeds and nothing queues
	// behind another host (lab 2026-12-13: hsim-reg on vps-1 stalled 20s).
	if m.certificateLoadFailedRecently(key) {
		return nil, errors.New("certificate missing or expired")
	}
	done := m.recheckCertificate(key, name)
	// Right after a start the certificates are not loaded yet: a handshake
	// waits for its host's load as long as the first seconds allow. A host
	// with no certificate at all ends its load with a failure and is answered
	// as before.
	wait := certificateHandshakeWait
	if left := certificateStartGrace - time.Since(m.openedAt); left > wait {
		wait = left
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-ctx.Done():
	}
	if pairs, ok := m.staleCertificateVersions(key); ok {
		return pairs, nil
	}
	if m.certificateLoadFailedRecently(key) {
		return nil, errors.New("certificate missing or expired")
	}
	return nil, ErrCertificatePending
}

// ErrNoVoterReachable and ErrNoCurrentState are returned by a certificate
// source whose read failed only because no voter answered (the mesh is not
// back yet after a start, or a voter went down) or because the node's view of
// the state cannot be read now (the leader is going down). They say nothing
// about the certificate: a handshake that has none to serve tries again until
// its own time ends; a withdrawn or missing certificate is refused at once.
var (
	ErrNoVoterReachable = errors.New("no voter answered")
	ErrNoCurrentState   = errors.New("no current state yet")
)

// transientCertificateError says a failed load may succeed a moment later.
func transientCertificateError(err error) bool {
	return err != nil && (errors.Is(err, ErrNoVoterReachable) || errors.Is(err, ErrNoCurrentState)) && !errors.Is(err, ErrCertificateWithdrawn)
}

// certificateKeyRetry is how often a load right after a start asks again.
var certificateKeyRetry = 250 * time.Millisecond

// ErrCertificatePending means the certificate is still being loaded.
var ErrCertificatePending = errors.New("certificate is being loaded")

// ErrCertificateKeyPending is returned by a certificate source that would
// have to ask another node for the key: the caller loads it in the
// background instead.
var ErrCertificateKeyPending = errors.New("certificate key must come from another node")

// certificateHandshakeWait is how long a handshake waits for its own host's
// background load. certificateFailureBackoff is how long a failed load is
// not tried again.
var (
	certificateHandshakeWait = 2 * time.Second
	// certificateStartGrace is how long after the manager opened a handshake
	// may wait for its host's first load.
	certificateStartGrace     = 20 * time.Second
	certificateFailureBackoff = 5 * time.Second
	certificateLoadSlotCount  = 4
)

func (m *Manager) certificateLoadFailedRecently(key string) bool {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	state := m.certificateCache[key]
	return state.lastError == "certificate-load-failed" && time.Now().UnixMilli()-state.checkedAt < certificateFailureBackoff.Milliseconds()
}

// certificateLocalWait bounds a read of the node's own committed state.
var certificateLocalWait = 5 * time.Second

// localCertificateVersions reads key's pairs from this node's committed state
// and caches them like a load. It never records an error and never clears
// what the cache holds: a host missing locally, or a failed local read, is
// simply not answered here.
func (m *Manager) localCertificateVersions(ctx context.Context, key, name string) ([]CertificateVersion, bool) {
	m.certMu.Lock()
	source := m.certificateLocalSource
	prior := m.certificateCache[key]
	previous := append([]CertificateVersion(nil), prior.pairs...)
	m.certMu.Unlock()
	if source == nil || m.ctx == nil {
		return nil, false
	}
	// A withdrawal the current view just reported must not be undone by this
	// node's older committed state while it catches up.
	if prior.lastError == "certificate-withdrawn" && time.Now().UnixMilli()-prior.checkedAt < certificateStaleServe.Milliseconds() {
		return nil, false
	}
	loadCtx, cancel := context.WithTimeout(ctx, certificateLocalWait)
	pairs, err := source(loadCtx, name, previous)
	cancel()
	now := time.Now()
	if err != nil || validateCertificatePairs(name, pairs, now) != nil {
		return nil, false
	}
	m.certMu.Lock()
	defer m.certMu.Unlock()
	if m.certificateCache == nil {
		m.certificateCache = map[string]certificateState{}
	}
	if _, exists := m.certificateCache[key]; !exists && len(m.certificateCache) >= 1024 {
		return append([]CertificateVersion(nil), pairs...), true // served, not cached: the cache is full
	}
	// Not "checked": the cache window (1s) must not hide the recheck against the
	// current view that follows; the stale-serve window (30s) answers meanwhile.
	state := certificateState{pairs: pairs, loadedAt: now.UnixMilli(), checkedAt: now.UnixMilli() - 1000}
	for _, p := range pairs {
		state.public = append(state.public, CertificateObservation{Host: name, Fingerprint: p.Fingerprint, Family: keyFamily(p.Certificate.Leaf), NotAfter: p.NotAfter, LoadedAt: state.loadedAt})
	}
	m.certificateCache[key] = state
	return append([]CertificateVersion(nil), pairs...), true
}

// certificateStaleServe is how long after its last good check a pair may
// serve while the next check is still running.
var certificateStaleServe = 30 * time.Second

// staleCertificateVersions returns the cached pairs of key when they were
// checked within certificateStaleServe and are not expired.
func (m *Manager) staleCertificateVersions(key string) ([]CertificateVersion, bool) {
	m.certMu.Lock()
	defer m.certMu.Unlock()
	prior := m.certificateCache[key]
	now := time.Now()
	if prior.checkedAt == 0 || len(prior.pairs) == 0 || prior.lastError != "" && prior.lastError != "certificate-load-failed" && prior.lastError != "certificate-load-pending" || now.UnixMilli()-prior.loadedAt >= certificateStaleServe.Milliseconds() {
		return nil, false
	}
	valid := []CertificateVersion{}
	for _, pair := range prior.pairs {
		if now.Unix() < pair.NotAfter {
			valid = append(valid, pair)
		}
	}
	return valid, len(valid) != 0
}

// recheckCertificate starts one background load of key unless one runs, and
// returns a channel that closes when the load ends.
func (m *Manager) recheckCertificate(key, name string) <-chan struct{} {
	m.certMu.Lock()
	if m.certRechecks == nil {
		m.certRechecks = map[string]chan struct{}{}
	}
	if running, ok := m.certRechecks[key]; ok {
		m.certMu.Unlock()
		return running
	}
	done := make(chan struct{})
	background := m.ctx
	if background == nil {
		background = context.Background() // a manager that was not opened (tests)
	}
	if background.Err() != nil {
		m.certMu.Unlock()
		close(done)
		return done
	}
	m.certRechecks[key] = done
	m.certMu.Unlock()
	go func() {
		defer func() {
			m.certMu.Lock()
			delete(m.certRechecks, key)
			m.certMu.Unlock()
			close(done)
		}()
		_, _ = m.loadCertificateVersions(background, key, name)
	}()
	return done
}

// loadCertificateVersions loads key's pairs from the source, one load at
// a time, and records the result in the cache.
func (m *Manager) loadCertificateVersions(ctx context.Context, key, name string) ([]CertificateVersion, error) {
	// Loads of different hosts run side by side (a few at once); one host
	// loads once (recheckCertificate), so a load stuck on a key read holds
	// no other host's handshake.
	m.certMu.Lock()
	if m.certLoadSlots == nil {
		m.certLoadSlots = make(chan struct{}, certificateLoadSlotCount)
	}
	slots := m.certLoadSlots
	m.certMu.Unlock()
	// A load holds a slot only while it asks: between two tries of a key read
	// that no voter answers it gives the slot back, so hosts that wait for a
	// voter never keep another host's first load waiting.
	holding := false
	take := func() bool {
		select {
		case slots <- struct{}{}:
			holding = true
			return true
		case <-ctx.Done():
			return false
		}
	}
	give := func() {
		if holding {
			holding = false
			<-slots
		}
	}
	if !take() {
		return nil, ctx.Err()
	}
	defer give()
	if pairs, hit := m.cachedCertificateVersions(key); hit {
		if len(pairs) == 0 {
			return nil, errors.New("certificate missing or expired")
		}
		return pairs, nil
	}
	m.certMu.Lock()
	source := m.certificateSource
	previous := append([]CertificateVersion(nil), m.certificateCache[key].pairs...)
	m.certMu.Unlock()
	var pairs []CertificateVersion
	var err error
	if source == nil {
		err = ErrRoute
	} else {
		// Bound it, so a key read that cannot reach a voter ends.
		loadCtx, cancel := context.WithTimeout(ctx, certificateLoadWait)
		pairs, err = source(loadCtx, name, previous)
		cancel()
		// No voter answered or the state cannot be read now (right after a
		// start the mesh may not be back, or the leader is going down): ask
		// again until the handshake's own time is over, which is the start
		// window after a start and a handshake's wait later. A withdrawn or
		// missing certificate and every other failure end the load as before.
		until := time.Now().Add(certificateHandshakeWait)
		if start := m.openedAt.Add(certificateStartGrace); start.After(until) {
			until = start
		}
		for transientCertificateError(err) && time.Now().Before(until) {
			give()
			wait := time.NewTimer(certificateKeyRetry)
			select {
			case <-wait.C:
			case <-ctx.Done():
				wait.Stop()
			}
			if ctx.Err() != nil || !take() {
				break
			}
			loadCtx, cancel = context.WithTimeout(ctx, certificateLoadWait)
			pairs, err = source(loadCtx, name, previous)
			cancel()
		}
	}
	now := time.Now()
	if err == nil {
		err = validateCertificatePairs(name, pairs, now)
	}
	m.certMu.Lock()
	defer m.certMu.Unlock()
	if m.certificateCache == nil {
		m.certificateCache = map[string]certificateState{}
	}
	if _, exists := m.certificateCache[key]; !exists && len(m.certificateCache) >= 1024 {
		oldest := ""
		var checked int64
		for candidate, state := range m.certificateCache {
			if oldest == "" || state.checkedAt < checked || state.checkedAt == checked && candidate < oldest {
				oldest, checked = candidate, state.checkedAt
			}
		}
		delete(m.certificateCache, oldest)
	}
	state := m.certificateCache[key]
	if err == nil {
		state = certificateState{pairs: pairs, loadedAt: now.UnixMilli()}
		for _, p := range pairs {
			state.public = append(state.public, CertificateObservation{Host: name, Fingerprint: p.Fingerprint, Family: keyFamily(p.Certificate.Leaf), NotAfter: p.NotAfter, LoadedAt: state.loadedAt})
		}
	} else if errors.Is(err, ErrCertificateWithdrawn) {
		clear(state.pairs)
		state.pairs = nil
		state.lastError = "certificate-withdrawn"
	} else if transientCertificateError(err) {
		// No voter answered or the state could not be read: the next handshake
		// of the host starts a new load at once (still one at a time per host).
		state.lastError = "certificate-load-pending"
	} else {
		state.lastError = "certificate-load-failed"
	}
	if err != nil && ctx.Err() == nil {
		// Once per cause until the host loads (or the cause changes).
		if msg := err.Error(); state.logged != msg {
			state.logged = msg
			logsub.Warnf(logsub.Ingress, "ingress: certificate for %s not loaded: %v", name, err)
		}
	}
	state.checkedAt = now.UnixMilli()
	valid := []CertificateVersion{}
	for _, pair := range state.pairs {
		if now.Unix() < pair.NotAfter {
			valid = append(valid, pair)
		}
	}
	state.pairs = valid // expired keys/chains leave the cache; public metadata remains
	m.certificateCache[key] = state
	if len(valid) == 0 {
		return nil, errors.New("certificate missing or expired")
	}
	return append([]CertificateVersion(nil), valid...), nil
}

func keyFamily(leaf *x509.Certificate) string {
	if leaf == nil {
		return ""
	}
	if _, ok := leaf.PublicKey.(*ecdsa.PublicKey); ok {
		return "ecdsa"
	}
	return "rsa"
}

// chooseCertificate picks the pair the client supports, ECDSA first.
func chooseCertificate(hello *tls.ClientHelloInfo, pairs []CertificateVersion) *tls.Certificate {
	sort.SliceStable(pairs, func(i, j int) bool {
		_, a := pairs[i].Certificate.Leaf.PublicKey.(*ecdsa.PublicKey)
		_, b := pairs[j].Certificate.Leaf.PublicKey.(*ecdsa.PublicKey)
		return a && !b
	})
	for at := range pairs {
		if hello.SupportsCertificate(&pairs[at].Certificate) == nil {
			return &pairs[at].Certificate
		}
	}
	return nil
}

// dynamicCertificateConfig selects by SNI host only. admit, when set,
// refuses a host before any certificate is loaded.
func (m *Manager) dynamicCertificateConfig(admit func(*tls.ClientHelloInfo, string) error) *tls.Config {
	return &tls.Config{SessionTicketsDisabled: true, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		// Right after a restart the tree wait (admit) and the first key
		// read (a non-voter asks a voter, once the mesh is back) can take
		// longer than the handshake deadline the server set on the
		// connection (ReadHeaderTimeout). The rest of a handshake that
		// waited gets its own deadline, or the client loses the
		// connection the moment the key arrives (lab 2026-12-06: 13s on
		// the tree, 17s and 26s on the key).
		started := time.Now()
		defer func() {
			if time.Since(started) > time.Second && hello.Conn != nil {
				_ = hello.Conn.SetDeadline(time.Now().Add(gatewayHandshakeTimeout))
			}
		}()
		name := strings.ToLower(strings.TrimSuffix(hello.ServerName, "."))
		if admit != nil {
			if err := admit(hello, name); err != nil {
				if errors.Is(err, errUnroutedDomain) {
					// A registered domain's own host with no route: its
					// own certificate when the cluster has one for it,
					// else the fallback; either way the client reads a 404.
					if pairs, e := m.certificateVersions(hello.Context(), name); e == nil {
						if pair := chooseCertificate(hello, pairs); pair != nil {
							return pair, nil
						}
					}
					return fallbackCertificate()
				}
				if errors.Is(err, errUnknownHost) {
					// No route here: finish the handshake so the client
					// reads a 404 instead of a TLS alert.
					return fallbackCertificate()
				}
				return nil, err
			}
		}
		pairs, err := m.certificateVersions(hello.Context(), name)
		if err != nil {
			return nil, err
		}
		if pair := chooseCertificate(hello, pairs); pair != nil {
			return pair, nil
		}
		return nil, errors.New("no supported ingress certificate")
	}}
}
func (m *Manager) certificateObservations(s Spec) []CertificateObservation {
	m.expireCertificateCache()
	// Gateway state is read before certMu; the two locks are never nested.
	tlsRoutes := []Route{}
	for _, r := range m.treeRoutes(s) {
		if m.routeServesTLS(r) {
			tlsRoutes = append(tlsRoutes, r)
		}
	}
	m.certMu.Lock()
	defer m.certMu.Unlock()
	out := []CertificateObservation{}
	for key, state := range m.certificateCache {
		name := key
		used := false
		for _, r := range tlsRoutes {
			used = used || (r.Host == name || strings.HasPrefix(r.Host, "*.") && strings.HasSuffix(name, r.Host[1:]))
		}
		if !used {
			continue
		}
		if len(state.public) == 0 {
			out = append(out, CertificateObservation{Host: name, Error: "missing"})
			continue
		}
		for _, public := range state.public {
			observation := public
			observation.Error = state.lastError
			if time.Now().Unix() >= public.NotAfter {
				observation.Error = "expired"
			}
			out = append(out, observation)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		if out[i].Family != out[j].Family {
			return out[i].Family < out[j].Family // ecdsa before rsa
		}
		return bytes.Compare(out[i].Fingerprint[:], out[j].Fingerprint[:]) < 0
	})
	return out
}

// routeServesTLS reports whether a TLS gateway here serves the route's
// host: plain HTTP listeners consume no certificate and must not emit
// missing-certificate events.
func (m *Manager) routeServesTLS(route Route) bool {
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	for _, g := range m.gateways {
		if g.definition.TLS && g.treeKnowsHost(route.Host) {
			return true
		}
	}
	return false
}

// validateCertificatePairs checks what a source returned: every pair is a
// current leaf for name, matches its fingerprint and expiry, and its private
// key is the leaf's. It also sets each pair's parsed Leaf.
func validateCertificatePairs(name string, pairs []CertificateVersion, now time.Time) error {
	if len(pairs) == 0 {
		return ErrRoute
	}
	for at := range pairs {
		p := &pairs[at]
		if len(p.Certificate.Certificate) == 0 || p.Certificate.PrivateKey == nil {
			return ErrRoute
		}
		leaf, e := x509.ParseCertificate(p.Certificate.Certificate[0])
		if e != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
			return ErrRoute
		}
		if !strings.HasPrefix(name, "*.") && leaf.VerifyHostname(name) != nil {
			return ErrRoute
		}
		if sha256.Sum256(leaf.Raw) != p.Fingerprint || p.NotAfter != leaf.NotAfter.Unix() {
			return ErrRoute
		}
		signer, ok := p.Certificate.PrivateKey.(crypto.Signer)
		if !ok {
			return ErrRoute
		}
		public, e := x509.MarshalPKIXPublicKey(signer.Public())
		if e != nil || !bytes.Equal(public, leaf.RawSubjectPublicKeyInfo) {
			return ErrRoute
		}
		p.Certificate.Leaf = leaf
	}
	return nil
}
