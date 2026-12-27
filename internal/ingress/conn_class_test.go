// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type countedClass struct {
	net.Conn
	realtime, ordinary *atomic.Int64
}

func (c countedClass) SetRealtime() { c.realtime.Add(1) }
func (c countedClass) SetOrdinary() { c.ordinary.Add(1) }

// The connection a request got is the one marked, through TLS too, and a
// reused one is ordinary again.
func TestConnClassFollowsTheRequestsConnection(t *testing.T) {
	for name, start := range map[string]func(http.Handler) *httptest.Server{"plain": httptest.NewServer, "tls": httptest.NewTLSServer} {
		t.Run(name, func(t *testing.T) {
			server := start(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			defer server.Close()
			var realtime, ordinary atomic.Int64
			transport := server.Client().Transport.(*http.Transport).Clone()
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				c, err := (&net.Dialer{}).DialContext(ctx, network, address)
				return countedClass{c, &realtime, &ordinary}, err
			}
			defer transport.CloseIdleConnections()
			for range 2 {
				class := &connClass{}
				request, err := http.NewRequestWithContext(class.trace(context.Background()), http.MethodGet, server.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				response, err := transport.RoundTrip(request)
				if err != nil {
					t.Fatal(err)
				}
				class.realtime()
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
			}
			if realtime.Load() != 2 || ordinary.Load() != 1 {
				t.Fatalf("%d realtime and %d ordinary marks", realtime.Load(), ordinary.Load())
			}
		})
	}
}
