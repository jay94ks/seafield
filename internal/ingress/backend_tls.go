// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"
)

// BackendTLS makes ingress re-encrypt to a backend that serves TLS itself,
// such as a registry owner. ServerName is the SNI and the host whose store
// certificates the backend's leaf must equal; system trust is never used.
// The request's Host header is kept as it is.
type BackendTLS struct {
	ServerName string
}

// BackendCertificateSource returns the IDs (leaf DER SHA-256) of the store
// certificates linked to host now. It reads no private key material.
type BackendCertificateSource func(ctx context.Context, host string) ([][32]byte, error)

// SetBackendCertificateSource sets where TLS backends' leaves are checked.
// Without one every TLS backend handshake fails.
func (m *Manager) SetBackendCertificateSource(source BackendCertificateSource) {
	m.backendTrust.mu.Lock()
	defer m.backendTrust.mu.Unlock()
	m.backendTrust.source = source
	clear(m.backendTrust.hosts)
}

var errBackendCertificate = errors.New("ingress: backend certificate is not a store certificate of its host")

// backendTrustRefresh is how long a host's linked IDs are reused before the
// store is asked again; handshakes are rare because connections are pooled.
const backendTrustRefresh = 10 * time.Second

// backendTrustWait is how long a handshake waits for the current view before it
// answers from the remembered set.
var backendTrustWait = 2 * time.Second

// backendPreviousGrace is how long the IDs linked before the last change
// stay trusted: long enough for an owner to reload a rotated certificate,
// short enough that an unlinked certificate soon stops working.
const backendPreviousGrace = 10 * time.Minute

// backendTrust remembers each host's linked IDs and the set before the last
// change, so a backend still serving the previous certificate right after a
// rotation keeps working until it reloads.
type backendTrust struct {
	mu     sync.Mutex
	source BackendCertificateSource
	// local reads this node's own committed state (SetLocalBackendCertificateSource).
	local      BackendCertificateSource
	hosts      map[string]backendTrustState
	refreshing map[string]bool
}

type backendTrustState struct {
	current, previous    [][32]byte
	checkedAt, changedAt time.Time
}

// SetLocalBackendCertificateSource sets where a TLS backend's linked IDs are
// read from this node's own committed state, without waiting for the leader's
// current view. A host never checked on this node answers from it while the
// current view is read in the background.
func (m *Manager) SetLocalBackendCertificateSource(source BackendCertificateSource) {
	m.backendTrust.mu.Lock()
	defer m.backendTrust.mu.Unlock()
	m.backendTrust.local = source
}

// verify checks leaf against the host's linked IDs. A host checked before
// answers from what is remembered while a stale set is refreshed in the
// background (one refresh per host): after a restart, or on a node that lags
// the leader, the current-view read can take minutes and must not hold every
// backend handshake and health check (vps-1 2026-12-12). A host never checked
// answers from the node's local committed state when that has it, and
// otherwise waits for the current view as before.
func (t *backendTrust) verify(ctx context.Context, host string, leaf []byte) error {
	id := sha256.Sum256(leaf)
	t.mu.Lock()
	state, known := t.hosts[host]
	source, local := t.source, t.local
	fresh := known && time.Since(state.checkedAt) < backendTrustRefresh
	t.mu.Unlock()
	if !fresh {
		if source == nil {
			return errBackendCertificate
		}
		switch {
		case known:
			// Ask the current view, but for no longer than backendTrustWait: a
			// node that lags the leader answers from what it remembers while
			// the read goes on in the background. Any other failure refuses
			// this handshake, as before.
			waitCtx, cancel := context.WithTimeout(ctx, backendTrustWait)
			ids, err := source(waitCtx, host)
			timedOut := waitCtx.Err() != nil && ctx.Err() == nil
			cancel()
			switch {
			case err == nil:
				state = t.record(host, ids, false)
			case timedOut:
				t.refresh(host, source)
			default:
				return errors.Join(errBackendCertificate, err)
			}
		case local != nil:
			if ids, err := local(ctx, host); err == nil && len(ids) > 0 {
				state = t.record(host, ids, true)
				t.refresh(host, source)
				break
			}
			fallthrough
		default:
			ids, err := source(ctx, host)
			if err != nil {
				// A failed read fails only this handshake; the next one asks
				// again and the remembered sets stay as they were.
				return errors.Join(errBackendCertificate, err)
			}
			state = t.record(host, ids, false)
		}
	}
	if slices.Contains(state.current, id) || slices.Contains(state.previous, id) && time.Since(state.changedAt) < backendPreviousGrace {
		return nil
	}
	return errBackendCertificate
}

// record stores ids as the host's current set. fromLocal marks a set read from
// the node's own state: it is not "checked", so the next handshake refreshes it.
func (t *backendTrust) record(host string, ids [][32]byte, fromLocal bool) backendTrustState {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hosts == nil {
		t.hosts = map[string]backendTrustState{}
	}
	state := t.hosts[host]
	if !slices.Equal(state.current, ids) {
		state.previous, state.changedAt = state.current, time.Now()
	}
	state.current, state.checkedAt = ids, time.Now()
	if fromLocal {
		state.checkedAt = time.Now().Add(-backendTrustRefresh)
	}
	t.hosts[host] = state
	return state
}

// refresh reads host's linked IDs from the current view in the background,
// unless one such read runs. A failed read keeps what is remembered.
func (t *backendTrust) refresh(host string, source BackendCertificateSource) {
	t.mu.Lock()
	if t.refreshing == nil {
		t.refreshing = map[string]bool{}
	}
	if t.refreshing[host] {
		t.mu.Unlock()
		return
	}
	t.refreshing[host] = true
	t.mu.Unlock()
	go func() {
		defer func() {
			t.mu.Lock()
			delete(t.refreshing, host)
			t.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), certificateLoadWait)
		defer cancel()
		if ids, err := source(ctx, host); err == nil {
			t.record(host, ids, false)
		}
	}()
}

// backendServerKey carries a request's TLS backend server name to the
// backend transport.
type backendServerKey struct{}

func withBackendServer(ctx context.Context, b BackendSpec) context.Context {
	ctx = withBackendGrant(ctx, b)
	if b.TLS == nil {
		return ctx
	}
	return context.WithValue(ctx, backendServerKey{}, b.TLS.ServerName)
}

// backendTransports sends plain backends over one transport without
// keep-alive, as before, and TLS backends over one pooled transport per
// server name: the owner's connections are reused across requests.
type backendTransports struct {
	plain *http.Transport
	make  func(serverName string) *http.Transport
	mu    sync.Mutex
	tls   map[string]*http.Transport
}

func (t *backendTransports) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return t.plain.RoundTrip(r)
	}
	name, _ := r.Context().Value(backendServerKey{}).(string)
	if name == "" {
		return nil, errBackendCertificate
	}
	t.mu.Lock()
	transport := t.tls[name]
	if transport == nil {
		if t.tls == nil {
			t.tls = map[string]*http.Transport{}
		}
		transport = t.make(name)
		t.tls[name] = transport
	}
	t.mu.Unlock()
	return transport.RoundTrip(r)
}

// close drops every pooled connection; the instance is stopping.
func (t *backendTransports) close() {
	t.plain.CloseIdleConnections()
	t.mu.Lock()
	defer t.mu.Unlock()
	for name, transport := range t.tls {
		transport.CloseIdleConnections()
		delete(t.tls, name)
	}
}

// newBackendTransports builds the instance's backend transports for s.
func (i *instance) newBackendTransports(s Spec) *backendTransports {
	dial := i.dialBackend(s)
	response := longestResponse(s)
	plain := &http.Transport{Proxy: nil, DialContext: dial, DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: response, MaxResponseHeaderBytes: int64(s.MaxHeaderBytes), ForceAttemptHTTP2: false}
	trust := &i.manager.backendTrust
	parent := i.manager.ctx
	return &backendTransports{plain: plain, make: func(name string) *http.Transport {
		config := &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errBackendCertificate
			}
			ctx, cancel := context.WithTimeout(parent, time.Duration(s.DialTimeoutMS)*time.Millisecond+time.Second)
			defer cancel()
			return trust.verify(ctx, name, cs.PeerCertificates[0].Raw)
		}}
		return &http.Transport{Proxy: nil, DialContext: dial, TLSClientConfig: config, TLSHandshakeTimeout: time.Duration(s.DialTimeoutMS) * time.Millisecond, DisableCompression: true, ResponseHeaderTimeout: response, MaxResponseHeaderBytes: int64(s.MaxHeaderBytes), ForceAttemptHTTP2: false, MaxIdleConnsPerHost: s.MaxRequests, IdleConnTimeout: 90 * time.Second}
	}}
}

func validBackendServer(name string) bool {
	h, ok := host(name)
	return ok && h == name
}
