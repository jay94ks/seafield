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
	hosts  map[string]backendTrustState
}

type backendTrustState struct {
	current, previous    [][32]byte
	checkedAt, changedAt time.Time
}

func (t *backendTrust) verify(ctx context.Context, host string, leaf []byte) error {
	id := sha256.Sum256(leaf)
	t.mu.Lock()
	state, known := t.hosts[host]
	source := t.source
	fresh := known && time.Since(state.checkedAt) < backendTrustRefresh
	t.mu.Unlock()
	if !fresh {
		if source == nil {
			return errBackendCertificate
		}
		ids, err := source(ctx, host)
		if err != nil {
			// A failed read fails only this handshake; the next one asks
			// again and the remembered sets stay as they were.
			return errors.Join(errBackendCertificate, err)
		}
		t.mu.Lock()
		if t.hosts == nil {
			t.hosts = map[string]backendTrustState{}
		}
		state = t.hosts[host]
		if !slices.Equal(state.current, ids) {
			state.previous, state.changedAt = state.current, time.Now()
		}
		state.current, state.checkedAt = ids, time.Now()
		t.hosts[host] = state
		t.mu.Unlock()
	}
	if slices.Contains(state.current, id) || slices.Contains(state.previous, id) && time.Since(state.changedAt) < backendPreviousGrace {
		return nil
	}
	return errBackendCertificate
}

// backendServerKey carries a request's TLS backend server name to the
// backend transport.
type backendServerKey struct{}

func withBackendServer(ctx context.Context, b BackendSpec) context.Context {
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
