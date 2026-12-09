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

// Root-fix problem 2: two ingress nodes serve one tree (no Placement means
// every ingress node), so one node restarting leaves the other answering.
// A Placement naming one node keeps the path there only.
func TestTwoIngressNodesServeOneTree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer backend.Close()
	port := netip.MustParseAddrPort(sfcptest.Port(t)).Port()
	type node struct {
		m       *Manager
		address netip.AddrPort
	}
	var nodes []node
	for n, name := range []string{"node-a", "node-b"} {
		m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		// The same port on two addresses, as two servers would listen.
		address := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, byte(n + 2)}), port)
		if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{port}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
			t.Fatal(err)
		}
		if err = m.SetBlocks(1, name, nil, uint64(time.Now().Unix())); err != nil {
			t.Fatal(err)
		}
		s := sharedTestSpec("team", "app", "a.test", backend.URL)
		s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
		if err = m.Reconcile(ctx, "app", 1, 1, &s); err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, node{m, address})
	}
	host := "a.test:" + strconv.Itoa(int(port))
	to := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	tr := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", to))
	for _, n := range nodes {
		n.m.SetTree(2, tr, treeTestResolver)
		n.m.OpenTree()
	}
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	get := func(n node) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+n.address.String()+"/", nil)
		req.Host = "a.test"
		res, err := client.Do(req)
		if err != nil {
			return -1
		}
		res.Body.Close()
		return res.StatusCode
	}
	until := func(n node, want int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for got := get(n); got != want; got = get(n) {
			if time.Now().After(deadline) {
				t.Fatal(n.address, "answered", got, "want", want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	until(nodes[0], 200)
	until(nodes[1], 200)
	// A Placement naming node-a keeps the path there.
	placed := treeApply(t, tr, treeOp(t, tree.OpPlacementSet, "a.test", tree.PlacementValue{Kind: tree.PointHost, Placement: []tree.Place{{Node: "node-a"}}}))
	for _, n := range nodes {
		n.m.SetTree(3, placed, treeTestResolver)
	}
	until(nodes[0], 200)
	until(nodes[1], 404)
	// Without it again, node-a going away leaves node-b answering.
	for _, n := range nodes {
		n.m.SetTree(4, tr, treeTestResolver)
	}
	nodes[0].m.Close()
	until(nodes[0], -1)
	until(nodes[1], 200)
}
