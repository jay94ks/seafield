// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A connection to an app on another node is counted while it is open,.
func TestGrantedConnectionIsCounted(t *testing.T) {
	for name, end := range map[string]string{"the app ends": "app", "the client leaves": "client"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finish := make(chan struct{})
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: one\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-finish:
				case <-r.Context().Done():
				}
			}))
			defer app.Close()
			gateway, owner := grantMesh(t, strings.TrimPrefix(app.URL, "http://"), false)
			deps := &meshGrantDeps{grantDeps: grantDeps{boundaryDependencies: boundaryDependencies{}}, mesh: gateway, owner: owner}
			address, m := startGrantOnlyManager(t, ctx, deps, RouteLimits{TimeoutMS: 30_000, IdleMS: 30_000, ResponseMS: 5000, BodyBytes: 1024, Requests: 8})
			open := func() uint64 {
				return m.Metrics(grantOnlyKey, uint64(time.Now().UnixMilli())).Instance.OpenConnections
			}
			reach := func(want uint64) {
				t.Helper()
				for deadline := time.Now().Add(5 * time.Second); open() != want; time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%d open connections, want %d", open(), want)
					}
				}
			}
			client, err := net.Dial("tcp", address.String())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			_ = client.SetDeadline(time.Now().Add(10 * time.Second))
			if _, err = io.WriteString(client, "GET / HTTP/1.1\r\nHost: g.test\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewReader(client)
			for {
				line, err := lines.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(line, "data: one") {
					break
				}
			}
			reach(1)
			if end == "app" {
				close(finish)
			} else {
				_ = client.Close()
			}
			reach(0)
		})
	}
}
