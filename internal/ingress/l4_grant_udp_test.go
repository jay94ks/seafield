// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
)

// A udp seat on a gateway that is not a member of the app's network reaches
// the backend through its owner, on the same limited rule as a tcp grant: it
// asks for the granted backend it selected and nothing else. The grant
// refusal closes the flow and the seat keeps serving.
func TestL4UDPSeatReachesAGrantedBackendThroughItsDatagramChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no udp here:", err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := echo.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = echo.WriteTo(buf[:n], from)
		}
	}()
	normal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	t.Cleanup(normal.Close)
	deps := &grantDeps{target: normal.Listener.Addr().String(), echo: echo.LocalAddr().String()}
	m, _ := startGrantAppAt(t, ctx, deps, normal.URL, "grant/app-g#1.0", true)

	m.SetNodeBind("127.0.0.1:1")
	f := &l4Fixture{m: m, port: uint16(netPort(t)), t: t, proto: "udp", config: `{"Sources":["127.0.0.0/8"]}`}
	f.book = permit.NewPortBook([32]byte{1})
	if f.book, err = f.book.Grant(permit.PortPermit{Tenant: "team", Node: "node-a", Lo: 1024, Hi: 65535}, f.book.Revision); err != nil {
		t.Fatal(err)
	}
	addr := "udp://node-a:" + strconv.Itoa(int(f.port))
	seat := tree.Op{Op: tree.OpRoutableSet, Address: addr, Value: mustMarshal(t, tree.RoutableValue{Kind: "udp", Routable: &tree.RoutableRef{Kind: "ingress/udp:v1", Resolved: "ingress/udp:v1", Config: []byte(f.config)}})}
	slot := tree.Op{Op: tree.OpSlotAdd, Address: addr, Value: mustMarshal(t, tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "grant/app-g#1.0", Service: "web", Port: 8080}}}})}
	r, err := tree.Apply(tree.Tree{}, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}, Ports: f.book}, []tree.Op{seat, slot}, 1)
	if err != nil {
		t.Fatal(err)
	}
	m.SetTree(3, r.Tree, treeTestResolver)
	m.OpenTree()
	f.sync()

	ping := func() bool {
		c, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(int(f.port)))
		if err != nil {
			return false
		}
		defer c.Close()
		for i := 0; i < 30; i++ {
			_, _ = c.Write([]byte("ping"))
			_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			b := make([]byte, 16)
			if n, err := c.Read(b); err == nil && string(b[:n]) == "ping" {
				return true
			}
		}
		return false
	}
	if !ping() {
		t.Fatal("the udp seat did not reach the granted backend")
	}
	if deps.packets.Load() == 0 {
		t.Fatal("the datagram channel did not carry it")
	}
	if b := deps.lastPacket.Load(); b == nil || b.Grant == nil || b.Task != "task/w2" || b.Address.IsValid() {
		t.Fatal("the grant names the selected backend and no address:", b)
	}
	denied := "denied"
	deps.refusePacket.Store(&denied)
	if ping() {
		t.Fatal("a refused grant still answered")
	}
}
