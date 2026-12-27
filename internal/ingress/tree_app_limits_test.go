// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// A tree slot without limits of its own takes the app's: an event stream
// lives past the Spec's request time limit.
func TestTreeSlotTakesTheAppsRouteLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for range 8 {
			_, _ = io.WriteString(w, "data: x\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
		}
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
	spec := sharedTestSpec("team", "app", "a.test", backend.URL)
	spec.Routes, spec.RequestTimeoutMS = nil, 700
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app"); o.Ready {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("not healthy", o)
		}
	}
	port := strconv.Itoa(int(address.Port()))
	toApp := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/", toApp))
	m.SetTree(1, tr, treeTestResolver)
	m.OpenTree()
	stream := func() (int, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/events", nil)
		req.Host = "a.test"
		response, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			return 0, err
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		return len(raw) / len("data: x\n\n"), err
	}
	if got, err := stream(); got >= 8 && err == nil {
		t.Fatal("without limits the Spec's time limit applies", got)
	}
	if views, found := m.RouteLimitViews("app"); !found || len(views) != 1 || views[0].Source != LimitsDefault || views[0].TimeoutMS != 700 || views[0].IdleMS != 0 {
		t.Fatal("default limits", views, found)
	}
	slot := tree.SlotID(mustAddress(t, "a.test:"+port+"/"), false, "")
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", slot}: {TimeoutMS: 20_000, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 64}})
	if got, err := stream(); got != 8 || err != nil {
		t.Fatal("stream under the app's limits", got, err)
	}
	// The line's requests is not applied, so none is listed.
	views, _ := m.RouteLimitViews("app")
	if len(views) != 1 || views[0].Source != LimitsFromApp || views[0].TimeoutMS != 20_000 || views[0].IdleMS != 5000 || views[0].ResponseMS != 500 || views[0].BodyBytes != 1024 || views[0].Requests != 0 || views[0].Route != "tree/"+slot+"/e" {
		t.Fatal("app limits", views)
	}
	if _, found := m.RouteLimitViews("other"); found {
		t.Fatal("a listener that is not here")
	}
	// The slot's own limits come first.
	own, _ := json.Marshal(RouteLimits{TimeoutMS: 700, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 2})
	got := m.slotLimits(tree.Slot{ID: slot, Limits: own}, AppSlot{"team", "app", slot}, spec)
	if got == nil || got.TimeoutMS != 700 {
		t.Fatal("slot limits", got)
	}
}

// A line's `requests`, written or left at its default of 64, is not applied:
// the instance's bound of 256 and its queue hold, and more than 64 event
// streams stay open.
func TestTreeSlotDoesNotApplyALinesRequests(t *testing.T) {
	m := &Manager{}
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", "s"}: {TimeoutMS: 20_000, IdleMS: 5000, ResponseMS: 500, BodyBytes: 1024, Requests: 64}})
	got := m.slotLimits(tree.Slot{ID: "s"}, AppSlot{"team", "app", "s"}, Spec{MaxRequests: 256})
	if got == nil || got.Requests != 256 {
		t.Fatal("route bound", got)
	}
	if err := m.SetLimits(Limits{MaxRequests: 512}); err != nil {
		t.Fatal(err)
	}
	if got = m.slotLimits(tree.Slot{ID: "s"}, AppSlot{"team", "app", "s"}, Spec{MaxRequests: 256}); got == nil || got.Requests != m.maxRequests(Spec{MaxRequests: 256}) {
		t.Fatal("route bound with node limits", got)
	}
}

// With a line saying `requests: 1` and an instance bound of 2, two requests
// run at once on the slot.
func TestTreeSlotServesPastALinesRequests(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var running atomic.Int32
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			running.Add(1)
			<-release
		}
	}))
	defer backend.Close()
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
	spec := sharedTestSpec("team", "app", "a.test", backend.URL)
	spec.Routes = nil
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app"); o.Ready {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("not healthy", o)
		}
	}
	port := strconv.Itoa(int(address.Port()))
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}))
	m.SetAppLimits(map[AppSlot]RouteLimits{{"team", "app", tree.SlotID(mustAddress(t, "a.test:"+port+"/"), false, "")}: {TimeoutMS: 20_000, IdleMS: 10_000, ResponseMS: 10_000, BodyBytes: 1024, Requests: 1}})
	m.SetTree(1, tr, treeTestResolver)
	m.OpenTree()
	for range 2 {
		go func() {
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+"/hold", nil)
			req.Host = "a.test"
			if response, err := http.DefaultClient.Do(req); err == nil {
				response.Body.Close()
			}
		}()
	}
	for deadline := time.Now().Add(3 * time.Second); running.Load() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("running at once", running.Load())
		}
	}
}
