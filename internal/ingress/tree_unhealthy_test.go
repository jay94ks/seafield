// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// One healthy and one unhealthy backend behind the tree, in one service or
// in two services the slot rotates between: every request goes to the
// healthy one (lab 2026-12-01: app.cmdlet.run, one service per task,
// answered 503 to every other request with backends-empty).
func TestTreeUnhealthyBackendLeavesTheHealthyOne(t *testing.T) {
	for _, c := range []struct {
		sick     string
		services bool
	}{{"failing", false}, {"hanging", false}, {"failing", true}, {"hanging", true}} {
		sick := c.sick
		name := sick
		if c.services {
			name += "-two-services"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "good") }))
			defer good.Close()
			release := make(chan struct{})
			bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if sick == "hanging" {
					select {
					case <-release:
					case <-r.Context().Done():
					}
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer bad.Close()
			defer close(release)
			m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			address := netip.MustParseAddrPort(sfcptest.Port(t))
			if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
				t.Fatal(err)
			}
			if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
				t.Fatal(err)
			}
			s := sharedTestSpec("team", "app-b", "b.test", good.URL)
			s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
			second := s.Services[0].Backends[0]
			second.ID, second.Task, second.Node = "w2", "task/w2", "node-b"
			second.Address, second.Port = netip.MustParseAddrPort(strings.TrimPrefix(bad.URL, "http://")).Addr(), netip.MustParseAddrPort(strings.TrimPrefix(bad.URL, "http://")).Port()
			entries := []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}
			if c.services {
				s.Services[0].ID = "good:8080"
				s.Services = append(s.Services, Service{ID: "bad:8080", Source: &ServiceSource{Service: "bad", Port: 8080}, Backends: []BackendSpec{second}})
				// The bad entry first: a plain rotation would land on it.
				entries = append([]tree.Entry{{ID: "e-bad", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "bad", Port: 8080}}}, entries...)
			} else {
				s.Services[0].Backends = append(s.Services[0].Backends, second)
			}
			if err = m.Reconcile(ctx, "app-b", 1, 1, &s); err != nil {
				t.Fatal(err)
			}
			wait := time.Now().Add(3 * time.Second)
			for o, _ := m.Observe("app-b"); !o.Started; o, _ = m.Observe("app-b") {
				if time.Now().After(wait) {
					t.Fatal("instance did not start", o)
				}
				time.Sleep(10 * time.Millisecond)
			}
			client := &http.Client{Timeout: 2 * time.Second}
			defer client.CloseIdleConnections()
			time.Sleep(300 * time.Millisecond) // several health rounds
			host := "b.test:" + strconv.Itoa(int(address.Port()))
			toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: entries}
			m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", toB)), treeTestResolver)
			m.OpenTree()
			for n := 0; n < 12; n++ {
				req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/", nil)
				req.Host = "b.test"
				response, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := io.ReadAll(response.Body)
				response.Body.Close()
				if response.StatusCode != 200 || string(raw) != "good" {
					o, _ := m.Observe("app-b")
					t.Fatalf("request %d: %d %q %+v", n, response.StatusCode, raw, o)
				}
			}
		})
	}
}
