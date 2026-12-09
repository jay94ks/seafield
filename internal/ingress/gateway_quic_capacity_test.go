// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// Actual UDP/QUIC/TLS, HTTP/3 multiplexing and the product Manager/dependency
// boundary. One connection's requests reach two apps through tree slots of
// one host; each app is charged once per connection, not per request.
func TestActualHTTP3SelectedAppConnectionCapacityAndCloseReturn(t *testing.T) {
	for _, name := range []string{"shared-listener"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			t.Cleanup(cancel)
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "backend "+r.URL.Path) }))
			t.Cleanup(service.Close)
			backend := service.URL
			certificate, trust := ingressCertificate(t)
			roots := trust.RootCAs
			m, err := openWithCertificates(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{}, certificate)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := m.Close(); err != nil {
					t.Error(err)
				}
			})
			endpoint := netip.MustParseAddrPort(ingressPort(t))
			address := endpoint.String()
			if err := m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{endpoint.Addr()}, Ports: []uint16{endpoint.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address, TLS: true, HTTP3: true}}}}, nil); err != nil {
				t.Fatal(err)
			}
			primaryKey := "ingress/app/tenant-a/primary/http"
			primary := sharedTestSpec("tenant-a", "primary", "example.test", backend)
			secondary := sharedTestSpec("tenant-a", "secondary", "example.test", backend)
			secondary.Routes[0].Prefix = "/b"
			secondary.MaxConnections = 1
			routeSpecsViaTree(t, m, []uint16{endpoint.Port()}, primary, secondary)
			if err := m.Reconcile(ctx, primaryKey, 1, 1, &primary); err != nil {
				t.Fatal(err)
			}
			wait := func(label string, condition func() bool) {
				t.Helper()
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for !condition() {
					select {
					case <-ctx.Done():
						t.Fatal(label, ctx.Err())
					case <-ticker.C:
					}
				}
			}
			wait("primary backend ready", func() bool { row, err := m.Observe(primaryKey); return err == nil && row.Ready })
			newClient := func() (*http.Client, *http3.Transport, *atomic.Int64) {
				t.Helper()
				dials := &atomic.Int64{}
				transport := &http3.Transport{TLSClientConfig: &tls.Config{RootCAs: roots.Clone(), ServerName: "example.test", MinVersion: tls.VersionTLS13}, Dial: func(ctx context.Context, address string, config *tls.Config, options *quic.Config) (*quic.Conn, error) {
					dials.Add(1)
					return quic.DialAddr(ctx, address, config, options)
				}}
				t.Cleanup(func() {
					if err := transport.Close(); err != nil {
						t.Error(err)
					}
				})
				return &http.Client{Transport: transport}, transport, dials
			}
			request := func(client *http.Client, authority, path string, expected int) {
				t.Helper()
				r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				r.Host = authority
				response, err := client.Do(r)
				if err != nil {
					t.Fatal("actual HTTP/3 request", authority, err)
				}
				body, readErr := io.ReadAll(response.Body)
				closeErr := response.Body.Close()
				if readErr != nil || closeErr != nil || response.ProtoMajor != 3 || response.StatusCode != expected || response.TLS == nil || response.TLS.NegotiatedProtocol != "h3" {
					t.Fatal("actual HTTP/3 result", authority, response.StatusCode, response.Proto, string(body), readErr, closeErr)
				}
				if expected == http.StatusOK && string(body) != "backend "+path {
					t.Fatal("selected backend was not reached", string(body))
				}
			}
			first, firstTransport, firstDials := newClient()
			request(first, "example.test", "/before", http.StatusOK)
			secondaryKey := "ingress/app/tenant-a/secondary/http"
			if err := m.Reconcile(ctx, secondaryKey, 1, 1, &secondary); err != nil {
				t.Fatal(err)
			}
			wait("secondary backend ready", func() bool { row, err := m.Observe(secondaryKey); return err == nil && row.Ready })
			m.mu.Lock()
			primaryInstance, secondaryInstance := m.instances[primaryKey], m.instances[secondaryKey]
			m.mu.Unlock()
			connections := func(primary, secondary int64) bool {
				return primaryInstance.connections.Load() == primary && secondaryInstance.connections.Load() == secondary
			}
			request(first, "example.test", "/after", http.StatusOK)
			request(first, "example.test", "/b/after", http.StatusOK)
			request(first, "example.test", "/b/after-again", http.StatusOK)
			if firstDials.Load() != 1 || !connections(1, 1) {
				t.Fatal("one native connection was omitted or counted per request", firstDials.Load(), primaryInstance.connections.Load(), secondaryInstance.connections.Load())
			}
			second, secondTransport, secondDials := newClient()
			request(second, "example.test", "/after", http.StatusOK)
			request(second, "example.test", "/b/after-rejected", http.StatusServiceUnavailable)
			if secondDials.Load() != 1 || !connections(2, 1) {
				t.Fatal("same-tenant authority bypassed selected app capacity", secondDials.Load(), primaryInstance.connections.Load(), secondaryInstance.connections.Load())
			}
			// Closing/draining response streams above must keep both selected
			// owners charged until the actual first QUIC connection closes.
			if err := firstTransport.Close(); err != nil {
				t.Fatal(err)
			}
			wait("actual first QUIC close returns every selected app", func() bool { return connections(1, 0) })
			request(second, "example.test", "/b/after-return", http.StatusOK)
			request(second, "example.test", "/b/after-repeat", http.StatusOK)
			if secondDials.Load() != 1 || !connections(1, 1) {
				t.Fatal("released capacity was not reassigned once on the existing second connection", secondDials.Load(), primaryInstance.connections.Load(), secondaryInstance.connections.Load())
			}
			if err := secondTransport.Close(); err != nil {
				t.Fatal(err)
			}
			wait("actual final QUIC close returns both app owners", func() bool { return connections(0, 0) })
		})
	}
}
