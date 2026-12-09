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
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// lab 2026-12-06 11:53 KST: a request on the stopping sfcd got "connection
// reset" because Close closed the gateways hard. Close now lets requests in
// flight finish first.
func TestCloseLetsRequestsInFlightFinish(t *testing.T) {
	testRequestsInFlightFinish(t, func(m *Manager, _ context.CancelFunc) error { return m.Close() })
}

// lab 2026-12-06 12:24 KST: the app runtime cancelled its context before it
// reached ingress.Close, so the request was cut anyway. It now drains the
// gateways first; a cancel after that leaves the request whole.
func TestDrainBeforeCancelLetsRequestsInFlightFinish(t *testing.T) {
	testRequestsInFlightFinish(t, func(m *Manager, cancel context.CancelFunc) error {
		m.DrainGateways()
		cancel()
		return m.Close()
	})
}

func testRequestsInFlightFinish(t *testing.T, stop func(*Manager, context.CancelFunc) error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{}, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			time.Sleep(400 * time.Millisecond)
		}
		io.WriteString(w, "ok")
	}))
	defer backend.Close()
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
	s := sharedTestSpec("team", "app", "a.test", backend.URL)
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	host := "a.test:" + strconv.Itoa(int(address.Port()))
	to := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", to)), treeTestResolver)
	m.OpenTree()
	client := &http.Client{Timeout: 5 * time.Second}
	// The client's requests outlive the manager's context.
	reqCtx := context.Background()
	defer client.CloseIdleConnections()
	get := func(path string) (int, error) {
		req, _ := http.NewRequestWithContext(reqCtx, "GET", "http://"+address.String()+path, nil)
		req.Host = "a.test"
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		io.Copy(io.Discard, res.Body)
		return res.StatusCode, nil
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if code, _ := get("/"); code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backend never served")
		}
	}
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := get("/slow")
		done <- result{code, err}
	}()
	<-entered
	if err = stop(m, cancel); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.code != 200 {
		t.Fatal("request in flight cut by Close", r.code, r.err)
	}
}
