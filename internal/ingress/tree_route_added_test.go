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

// A route added to a running app's ingress (the tree gains a slot, the
// app's backend pool unchanged) takes effect without touching a request
// already in flight: the slow request on the old route finishes with its
// answer, and the new route answers at once.
func TestRouteAddedWhileARequestIsInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		}
		io.WriteString(w, "app "+r.URL.Path)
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
	spec := sharedTestSpec("team", "app", "a.test", backend.URL)
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, _ := m.Observe("app"); o.Ready {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the instance did not become healthy")
		}
	}
	port := strconv.Itoa(int(address.Port()))
	to := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	first := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/slow", to))
	m.SetTree(2, first, treeTestResolver)
	m.OpenTree()
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	get := func(path string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+path, nil)
		req.Host = "a.test"
		response, e := client.Do(req)
		if e != nil {
			return 0, e.Error()
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(raw)
	}
	type answer struct {
		code int
		body string
	}
	slow := make(chan answer, 1)
	go func() {
		code, body := get("/slow")
		slow <- answer{code, body}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the slow request never reached the backend")
	}
	if code, _ := get("/added"); code != 404 {
		t.Fatal("the route to add already answered", code)
	}
	// The route is added while /slow is still in flight.
	second := treeApply(t, first, treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/added", to))
	m.SetTree(3, second, treeTestResolver)
	if code, body := get("/added"); code != 200 || body != "app /added" {
		t.Fatal("the added route did not answer at once", code, body)
	}
	select {
	case a := <-slow:
		t.Fatal("the in-flight request ended before it was released", a)
	default:
	}
	close(release)
	select {
	case a := <-slow:
		if a.code != 200 || a.body != "app /slow" {
			t.Fatal("the in-flight request was cut by the route change", a)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the in-flight request never finished")
	}
	// A removed route stops answering the next request, and requests on the
	// route that stays see no error while the tree changes.
	stop, failed := make(chan struct{}), make(chan answer, 1)
	served := make(chan struct{}, 1)
	steady := make(chan struct{})
	go func() {
		defer close(steady)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if code, body := get("/slow"); code != 200 {
				select {
				case failed <- answer{code, body}:
				default:
				}
				return
			}
			select {
			case served <- struct{}{}:
			default:
			}
			select {
			case <-started: // the backend reports every /slow request
			default:
			}
		}
	}()
	<-served
	m.SetTree(4, first, treeTestResolver)
	if code, _ := get("/added"); code != 404 {
		t.Fatal("a removed route still answered", code)
	}
	select {
	case <-served:
	default:
	}
	<-served
	close(stop)
	<-steady
	select {
	case a := <-failed:
		t.Fatal("the route that stayed failed during the removal", a)
	default:
	}
}
