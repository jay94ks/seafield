// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackendTLSChecksStoreCertificateAndPoolsConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var conns atomic.Int32
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tls "+r.Host+" "+r.URL.Path)
	}))
	backend.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	backend.StartTLS()
	defer backend.Close()
	leaf := sha256.Sum256(backend.Certificate().Raw)
	listen := ingressPort(t)
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "https://"))
	s := limitSpec(addr, listen)
	s.Services[0].Backends[0].TLS = &BackendTLS{ServerName: "example.com"}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var asked atomic.Value
	trusted := [][32]byte{leaf}
	m.SetBackendCertificateSource(func(_ context.Context, host string) ([][32]byte, error) {
		asked.Store(host)
		return trusted, nil
	})
	key := "ingress/app/a"
	serveDirect(t, m, &s)
	if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	for {
		if o, e := m.Observe(key); e == nil && o.Ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("TLS backend never became healthy")
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	get := func() (int, string) {
		t.Helper()
		r, _ := http.NewRequestWithContext(ctx, "GET", "http://"+listen+"/v2/", nil)
		r.Host = "plain.test"
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	before := conns.Load()
	for range 3 {
		if code, body := get(); code != 200 || body != "tls plain.test /v2/" {
			t.Fatal("TLS backend request", code, body)
		}
	}
	if asked.Load() != "example.com" {
		t.Fatal("leaf not checked against the server name's store certificates", asked.Load())
	}
	if n := conns.Load() - before; n >= 3 {
		t.Fatal("TLS backend connections not pooled", n)
	}
	// A leaf the store does not link to the host is refused with 502.
	m.SetBackendCertificateSource(func(context.Context, string) ([][32]byte, error) { return [][32]byte{{1}}, nil })
	m.mu.Lock()
	i := m.instances[key]
	m.mu.Unlock()
	i.transport.close()
	if code, _ := get(); code != http.StatusBadGateway {
		t.Fatal("unknown backend leaf accepted", code)
	}
	i.mu.Lock()
	failure := i.lastProxyFailure
	i.mu.Unlock()
	if failure != "backend-certificate" {
		t.Fatal("certificate failure kind", failure)
	}
}

func TestBackendTrustKeepsPreviousCertificateForGrace(t *testing.T) {
	ctx := context.Background()
	old, next := []byte("old leaf"), []byte("new leaf")
	ids := [][32]byte{sha256.Sum256(old)}
	var fail error
	trust := &backendTrust{source: func(context.Context, string) ([][32]byte, error) { return ids, fail }}
	if trust.verify(ctx, "reg.example", old) != nil || trust.verify(ctx, "reg.example", next) == nil {
		t.Fatal("current set")
	}
	expire := func() {
		trust.mu.Lock()
		state := trust.hosts["reg.example"]
		state.checkedAt = time.Time{}
		trust.hosts["reg.example"] = state
		trust.mu.Unlock()
	}
	// Rotation: the owner may still serve the old leaf until it reloads.
	ids = [][32]byte{sha256.Sum256(next)}
	expire()
	if trust.verify(ctx, "reg.example", next) != nil || trust.verify(ctx, "reg.example", old) != nil {
		t.Fatal("rotation refused the new or previous leaf")
	}
	trust.mu.Lock()
	state := trust.hosts["reg.example"]
	state.changedAt = time.Now().Add(-backendPreviousGrace)
	trust.hosts["reg.example"] = state
	trust.mu.Unlock()
	if trust.verify(ctx, "reg.example", old) == nil {
		t.Fatal("previous leaf trusted after the grace")
	}
	// A failed store read refuses the handshake and keeps what it knew.
	expire()
	fail = errors.New("store unavailable")
	if err := trust.verify(ctx, "reg.example", next); !errors.Is(err, errBackendCertificate) {
		t.Fatal("failed read accepted", err)
	}
	fail = nil
	if trust.verify(ctx, "reg.example", next) != nil {
		t.Fatal("recovered read")
	}
	if (&backendTrust{}).verify(ctx, "reg.example", next) == nil {
		t.Fatal("no source accepted a leaf")
	}
	// Spec: the server name is a canonical DNS name.
	for name, want := range map[string]bool{"reg.example": true, "Reg.example": false, "": false, "reg.example.": false, "a b": false} {
		s := limitSpec(netip.MustParseAddrPort("127.0.0.1:1"), "127.0.0.1:2")
		s.Services[0].Backends[0].TLS = &BackendTLS{ServerName: name}
		raw, _ := json.Marshal(s)
		if _, err := DecodeSpec(string(raw)); (err == nil) != want {
			t.Fatal("server name", name, err)
		}
	}
}
