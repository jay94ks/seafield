// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

type l4Fixture struct {
	m    *Manager
	port uint16
	book permit.PortBook
	t    *testing.T
	// config is the seat's Routable config; proto the seat's protocol.
	config, proto string
	backend       string
	// tree is the last tree installVPN installed.
	tree tree.Tree
}

func newL4Fixture(t *testing.T, extra ...tree.Op) *l4Fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app-b") }))
	t.Cleanup(backend.Close)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.SetNodeBind("127.0.0.1:1")
	spec := sharedTestSpec("team", "app-b", "b.test", backend.URL)
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app-b", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app-b"); o.Ready {
			break
		} else if time.Now().After(end) {
			t.Fatal("the instance did not become healthy", o)
		}
	}
	f := &l4Fixture{m: m, port: uint16(netPort(t)), t: t, proto: "tcp", backend: backend.Listener.Addr().String(), config: `{"Sources":["127.0.0.0/8"],"Limits":{"Connections":8}}`}
	f.book = permit.NewPortBook([32]byte{1})
	f.book, err = f.book.Grant(permit.PortPermit{Tenant: "team", Node: "node-a", Lo: 1024, Hi: 65535}, f.book.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func netPort(t *testing.T) int {
	_, p, err := net.SplitHostPort(sfcptest.Port(t))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return n
}

// install puts the tcp seat of team's app-b on node-a in the tree.
func (f *l4Fixture) install(slotOff bool) {
	f.t.Helper()
	addr := f.proto + "://node-a:" + strconv.Itoa(int(f.port))
	seat := tree.Op{Op: tree.OpRoutableSet, Address: addr, Value: mustMarshal(f.t, tree.RoutableValue{Kind: f.proto, Routable: &tree.RoutableRef{Kind: "ingress/" + f.proto + ":v1", Resolved: "ingress/" + f.proto + ":v1", Config: []byte(f.config)}})}
	slot := tree.Op{Op: tree.OpSlotAdd, Address: addr, Value: mustMarshal(f.t, tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}})}
	actor := tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}, Ports: f.book}
	r, err := tree.Apply(tree.Tree{}, actor, []tree.Op{seat, slot}, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	tr := r.Tree
	if slotOff {
		for id, s := range tr.Slots {
			s.Off = true
			tr.Slots[id] = s
		}
	}
	f.m.SetTree(2, tr, treeTestResolver)
	f.m.OpenTree()
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	return treeOp(t, "", "", v).Value
}

// get sends an HTTP/1.0 request through the seat and returns the reply.
func (f *l4Fixture) get() (string, error) {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = io.WriteString(c, "GET / HTTP/1.0\r\n\r\n"); err != nil {
		return "", err
	}
	b, err := io.ReadAll(c)
	if len(b) == 0 {
		return "", io.EOF
	}
	return string(b), err
}

func (f *l4Fixture) sync() {
	f.t.Helper()
	if err := f.m.SyncL4("node-a", f.book); err != nil {
		f.t.Fatal(err)
	}
}

func TestL4SeatServesTheTargetsLiveBackend(t *testing.T) {
	f := newL4Fixture(t)
	f.install(false)
	f.sync()
	body, err := f.get()
	if err != nil || !strings.Contains(body, "app-b") {
		t.Fatal("the seat did not reach the backend", body, err)
	}
}

func TestL4SeatStopsAndResumesWithItsPermitAndGate(t *testing.T) {
	f := newL4Fixture(t)
	f.install(false)
	f.sync()
	if _, err := f.get(); err != nil {
		t.Fatal(err)
	}
	// The permit is revoked: the service stops, the tree keeps the seat.
	good := f.book
	empty := permit.NewPortBook([32]byte{1})
	f.book = empty
	f.sync()
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), 300*time.Millisecond); err == nil {
		t.Fatal("a seat without a port grant still listens")
	}
	if len(f.m.tree.Load().view.Tree().Slots) != 1 {
		t.Fatal("the seat's record was lost with the grant")
	}
	// The permit returns: the service resumes by itself.
	f.book = good
	f.sync()
	if _, err := f.get(); err != nil {
		t.Fatal("the seat did not resume", err)
	}
	// A closed tree gate serves nothing.
	f.m.CloseTree()
	f.sync()
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), 300*time.Millisecond); err == nil {
		t.Fatal("a seat served behind a closed tree gate")
	}
	f.m.OpenTree()
	f.sync()
	if _, err := f.get(); err != nil {
		t.Fatal(err)
	}
	// Another node serves none of it.
	if err := f.m.SyncL4("node-z", f.book); err != nil {
		t.Fatal(err)
	}
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), 300*time.Millisecond); err == nil {
		t.Fatal("a seat of another node was served")
	}
}

func TestL4SeatSwitchedOffAndNoBackend(t *testing.T) {
	f := newL4Fixture(t)
	f.install(true)
	f.sync()
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), 300*time.Millisecond); err == nil {
		t.Fatal("a switched-off slot was served")
	}
	// A target that has no instance here: the client is closed, no reply.
	f.install(false)
	tr := f.m.tree.Load().view.Tree()
	for id, s := range tr.Slots {
		s.Entries[0].Target.Name = "missing"
		tr.Slots[id] = s
	}
	f.m.SetTree(3, tr, treeTestResolver)
	f.m.OpenTree()
	f.sync()
	if body, err := f.get(); err == nil {
		t.Fatal("a seat with no backend answered", body)
	}
}

// The seat's sources and limits come from its Routable config, and a change
// of them reaches the running service without a new listener.
func TestL4SeatReadsSourcesAndLimits(t *testing.T) {
	f := newL4Fixture(t)
	f.config = `{"Sources":["10.0.0.0/8"]}`
	f.install(false)
	f.sync()
	if _, err := f.get(); err == nil {
		t.Fatal("a client outside the seat's sources was served")
	}
	key := "tcp://node-a:" + strconv.Itoa(int(f.port))
	if st, _ := f.m.l4.engine.Stats(key); st.RefusedSource != 1 {
		t.Fatal(st)
	}
	f.config = `{"Sources":["127.0.0.0/8"],"Limits":{"Connections":1}}`
	f.install(false)
	f.sync()
	if _, err := f.get(); err != nil {
		t.Fatal(err)
	}
	// A config that does not read stops the seat with a reason.
	f.config = `{"Sources":`
	tr := f.m.tree.Load().view.Tree()
	for id, p := range tr.Points {
		p.Routable.Config = []byte(f.config)
		tr.Points[id] = p
	}
	f.m.SetTree(4, tr, treeTestResolver)
	f.sync()
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), 300*time.Millisecond); err == nil {
		t.Fatal("a seat with an unreadable config was served")
	}
}

// A udp seat carries datagrams to the target's backend over the app network
// and follows the same permit, gate and config rules.
func TestL4UDPSeatServesAndStopsWithItsPermit(t *testing.T) {
	f := newL4Fixture(t)
	f.proto = "udp"
	f.config = `{"Sources":["127.0.0.0/8"],"Limits":{"Flows":4}}`
	echo, err := net.ListenPacket("udp", f.backend)
	if err != nil {
		t.Skip("the backend's udp port is taken here:", err)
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
	f.install(false)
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
		t.Fatal("the udp seat did not reach the backend")
	}
	f.book = permit.NewPortBook([32]byte{1})
	f.sync()
	if ping() {
		t.Fatal("a udp seat without a port grant still answers")
	}
}
