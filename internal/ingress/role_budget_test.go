// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/rolebudget"
)

// One role on the node gets the whole quota: HTTP gateway connections are
// admitted up to it, the next is refused and nothing else is touched, a
// connection that ends gives its unit back, and the same connection takes no
// second unit for the same instance.
func TestHTTPConnectionsStayInsideTheIngressShareOfTheNodeBudget(t *testing.T) {
	r := newRestartRig(t)
	inst := r.m.instances["app-b"]
	if inst == nil {
		t.Fatal("no instance")
	}
	r.client.CloseIdleConnections()
	time.Sleep(50 * time.Millisecond)
	base := inst.connections.Load()
	b := rolebudget.New(2, 1<<20)
	r.m.SetRoleBudget(b)
	if got := b.Share(rolebudget.Ingress); got.Conns != 2 {
		t.Fatalf("a node that holds an instance has the whole quota: %+v", got)
	}
	first, second, third := &gatewayConn{}, &gatewayConn{}, &gatewayConn{}
	if !first.assign(inst, 100) || !second.assign(inst, 100) {
		t.Fatal("a connection inside the share was refused")
	}
	if !first.assign(inst, 100) {
		t.Fatal("the same connection takes no second unit")
	}
	if got := b.Used(rolebudget.Ingress); got.Conns != 2 {
		t.Fatalf("used %+v", got)
	}
	if third.assign(inst, 100) {
		t.Fatal("a connection past the share was admitted")
	}
	if inst.connections.Load() != base+2 {
		t.Fatalf("a refused connection stayed counted on the instance: %d", inst.connections.Load())
	}
	first.release()
	if got := b.Used(rolebudget.Ingress); got.Conns != 1 {
		t.Fatalf("the ended connection kept its unit: %+v", got)
	}
	if !third.assign(inst, 100) {
		t.Fatal("the freed unit was not given out")
	}
	// leave() gives the unit back as well.
	third.leave(inst)
	if got := b.Used(rolebudget.Ingress); got.Conns != 1 {
		t.Fatalf("leave kept the unit: %+v", got)
	}
	second.release()
	if got := b.Used(rolebudget.Ingress); got.Conns != 0 {
		t.Fatalf("used %+v", got)
	}
	// Without a budget nothing is charged and nothing is refused.
	r.m.SetRoleBudget(nil)
	for range 5 {
		if c := (&gatewayConn{}); !c.assign(inst, 100) {
			t.Fatal("a connection was refused with no budget")
		}
	}
}

// Long-lived connections (SSE) take units like any other and are never cut
// when the share falls; a request is served again as soon as a unit is free.
func TestLongLivedConnectionsAreNotCutWhenTheShareFalls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan struct{})
	r := newRestartRig(t)
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("sse") != "" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-events:
			case <-req.Context().Done():
			}
			return
		}
		io.WriteString(w, "ok")
	})
	r.server.Config.Handler = r.handler
	b := rolebudget.New(4, 1<<20)
	r.m.SetRoleBudget(b)
	open := func() (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+r.address.String()+"/?sse=1", nil)
		req.Host = "b.test"
		return (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}).Do(req)
	}
	res, err := open()
	if err != nil || res.StatusCode != 200 {
		t.Fatal("the stream did not open", err)
	}
	defer res.Body.Close()
	used := func() int64 { return b.Used(rolebudget.Ingress).Conns }
	for deadline := time.Now().Add(2 * time.Second); used() < 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the open stream is not counted")
		}
	}
	// A request on a connection of its own, as a new client makes it.
	fresh := func() int {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+r.address.String()+"/", nil)
		req.Host = "b.test"
		res, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return -1
		}
		res.Body.Close()
		return res.StatusCode
	}
	// The quota falls below what is open: the stream stays, new use waits.
	b.SetTotal(1, 1<<20)
	if code := fresh(); code == 200 {
		t.Fatal("a request past the shrunk share was served")
	}
	if used() != 1 {
		t.Fatalf("the open stream was cut: %d in use", used())
	}
	b.SetTotal(4, 1<<20)
	for deadline := time.Now().Add(3 * time.Second); fresh() != 200; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a request is still refused although a unit is free")
		}
	}
	close(events)
}

// The role is switched on by the manager itself when it holds an instance, so
// a budget whose owner has not flipped the switch never refuses the first
// connection; a manager that holds nothing is not active.
func TestIngressRoleWakesWithTheFirstConnection(t *testing.T) {
	empty, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { empty.Close() })
	if empty.RoleActive() {
		t.Fatal("a manager with nothing is active")
	}
	r := newRestartRig(t)
	if !r.m.RoleActive() {
		t.Fatal("a manager with an instance is not active")
	}
	b := rolebudget.New(2, 1<<20)
	r.m.SetRoleBudget(b)
	b.Disable(rolebudget.Ingress)
	c := &gatewayConn{}
	if !c.assign(r.m.instances["app-b"], 100) {
		t.Fatal("the first connection was refused for want of the switch")
	}
	c.release()
}

// The plan reserves the MaxConnections of every ingress instance of a node
// inside the node's limit and each instance refuses over its own limit first,
// so with ingress as the only role the budget never refuses a connection an
// instance would admit: every instance filled to its own limit leaves the
// budget exactly at the node's limit, and what is refused past that is
// refused by the instance, never by the budget.
func TestInstancesFilledToTheirLimitsNeverMeetTheBudget(t *testing.T) {
	r := newRestartRig(t)
	limits := []int{3, 2, 4}
	total := 0
	for _, l := range limits {
		total += l
	}
	b := rolebudget.New(int64(total), 1<<20)
	r.m.SetRoleBudget(b)
	var conns []*gatewayConn
	var owners []*instance
	for _, l := range limits {
		owner := &instance{manager: r.m}
		owners = append(owners, owner)
		for range l {
			c := &gatewayConn{}
			if !c.assign(owner, l) {
				t.Fatalf("an instance's own connection inside its limit %d was refused", l)
			}
			conns = append(conns, c)
		}
	}
	if got := b.Used(rolebudget.Ingress).Conns; got != int64(total) {
		t.Fatalf("budget holds %d, want the node limit %d", got, total)
	}
	// Past an instance's limit the instance says no, and the budget is not asked.
	for i, owner := range owners {
		if (&gatewayConn{}).assign(owner, limits[i]) {
			t.Fatalf("instance %d admitted a connection past its limit", i)
		}
	}
	if got := b.Used(rolebudget.Ingress).Conns; got != int64(total) {
		t.Fatalf("a refused connection changed the budget: %d", got)
	}
	// An administrator lowers the node's limit under what is reserved: new
	// connections stop at the lowered number, the open ones stay.
	b.SetTotal(int64(total)-1, 1<<20)
	conns[0].release()
	if (&gatewayConn{}).assign(owners[0], limits[0]) {
		t.Fatal("a connection passed the lowered node limit")
	}
	for _, c := range conns[1:] {
		c.release()
	}
	if got := b.Used(rolebudget.Ingress).Conns; got != 0 {
		t.Fatalf("budget still holds %d", got)
	}
}
