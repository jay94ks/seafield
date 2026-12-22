// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"github.com/jay94ks/seafield/internal/ingress/l4"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/rolebudget"
)

// A node that is an ingress gateway and a relay shares one connection quota:
// the ingress role's HTTP connections and L4 connections together stay inside
// its share, the relay's use is not touched by them, and the sum of every
// role's use never passes the quota.
func TestIngressHTTPAndL4ConnectionsShareTheNodeQuotaWithRelay(t *testing.T) {
	const quota = 6
	f := newL4Fixture(t)
	f.config = `{"Sources":["127.0.0.0/8"]}`
	b := rolebudget.New(quota, 1<<20)
	b.Enable(rolebudget.Ingress)
	b.Enable(rolebudget.Relay)
	f.m.SetRoleBudget(b)
	f.install(false)
	f.sync()
	total := func() int64 { return b.Used(rolebudget.Ingress).Conns + b.Used(rolebudget.Relay).Conns }

	// The relay fills its own half.
	for i := 0; i < 3; i++ {
		if err := b.Use(rolebudget.Relay, rolebudget.Cost{Conns: 1}); err != nil {
			t.Fatal(err)
		}
	}
	// One HTTP gateway connection of app-b takes a unit of the ingress share.
	inst := f.m.instances["app-b"]
	if inst == nil {
		t.Fatal("no instance")
	}
	http := &gatewayConn{}
	if !http.assign(inst, 100) {
		t.Fatal("an HTTP connection inside the share was refused")
	}
	// Two L4 connections take the rest of the ingress share; the next is refused.
	open := func() net.Conn {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(int(f.port)), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		return c
	}
	var held []net.Conn
	for i := 0; i < 2; i++ {
		c := open()
		held = append(held, c)
		_, _ = c.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
		buf := make([]byte, 1)
		if _, err := c.Read(buf); err != nil {
			t.Fatal("an L4 connection inside the share was not served:", err)
		}
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	if got := b.Used(rolebudget.Ingress); got.Conns != 3 || got.Bytes != 2*l4.TCPConnBytes {
		t.Fatal("ingress holds", got)
	}
	extra := open()
	defer extra.Close()
	_, _ = extra.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
	if n, _ := extra.Read(make([]byte, 1)); n != 0 {
		t.Fatal("an L4 connection past the ingress share was served")
	}
	if !http.assign(inst, 100) {
		t.Fatal("the same HTTP connection takes no second unit for the same ingress")
	}
	other := &gatewayConn{}
	if other.assign(inst, 100) {
		t.Fatal("a second HTTP connection past the share was admitted")
	}
	if total() > quota {
		t.Fatal("the roles together passed the node quota:", total())
	}
	if b.Used(rolebudget.Relay).Conns != 3 {
		t.Fatal("the ingress role took from the relay's share:", b.Used(rolebudget.Relay))
	}
	// Ending connections gives the units back.
	http.release()
	if got := b.Used(rolebudget.Ingress); got.Conns != 2 || got.Bytes != 2*l4.TCPConnBytes {
		t.Fatal(got)
	}
	// Without a budget nothing is charged.
	f.m.SetRoleBudget(nil)
	for _, c := range held {
		c.Close()
	}
}

// The ingress role switches itself on with the first instance or seat, before
// anything is served, so a budget whose owner has not flipped the switch yet
// never refuses the first connection; a manager with nothing is not active.
func TestIngressRoleWakesWithTheFirstInstanceAndSeat(t *testing.T) {
	empty, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	eb := rolebudget.New(8, 1<<20)
	empty.SetRoleBudget(eb)
	if empty.RoleActive() || eb.Share(rolebudget.Ingress) != (rolebudget.Cost{}) {
		t.Fatal("an empty manager is active or holds a share")
	}

	f := newL4Fixture(t) // holds an instance already
	b := rolebudget.New(8, 1<<20)
	f.m.SetRoleBudget(b)
	if !f.m.RoleActive() || b.Share(rolebudget.Ingress) != (rolebudget.Cost{Conns: 8, Bytes: 1 << 20}) {
		t.Fatalf("a budget given to a manager with an instance did not wake its role: %+v", b.Share(rolebudget.Ingress))
	}
	// A manager that gets its first instance after the budget wakes the role
	// in the same call, before the instance serves.
	spec := sharedTestSpec("team", "app-c", "c.test", "http://127.0.0.1:1")
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err := empty.Reconcile(context.Background(), "app-c", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	if !empty.RoleActive() || eb.Share(rolebudget.Ingress) != (rolebudget.Cost{Conns: 8, Bytes: 1 << 20}) {
		t.Fatalf("the first instance did not wake the role: %+v", eb.Share(rolebudget.Ingress))
	}
	f.install(false)
	f.sync()
	if !f.m.l4Active.Load() {
		t.Fatal("a served seat does not count as the role")
	}
	inst := f.m.instances["app-b"]
	if inst == nil || !(&gatewayConn{}).assign(inst, 100) {
		t.Fatal("the first HTTP connection was refused")
	}
}
