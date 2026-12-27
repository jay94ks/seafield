// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/app"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A deploy that has to stop its container first keeps it serving while the
// server cannot pull the new image, also across a restart of that server, and
// stops it only once the image is there.
func TestStopFirstKeepsServingUntilTheImageIsThere(t *testing.T) {
	x := stopFirstGateway(t)
	missing := "docker.io/library/nginx@sha256:" + strings.Repeat("b", 64)
	x.deploy("gw-web-2", missing, "two")
	x.waitsFor(missing)
	x.unbroken()
	// The restart itself cuts the gateway's path to the server for a moment.
	x.restartOwner()
	x.waitsFor(missing)
	c, code := x.c, 0
	c.Wait("the original answers after the restart", func() bool { code, _ = x.request(); return code == http.StatusOK })
	x.forget()
	time.Sleep(8 * time.Second)
	x.unbroken()
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	x.c.Nodes[0].Engine.Publish(cfg, missing)
	x.replaced("two")
}

// A deploy waiting for an image that does not exist is taken over by a
// corrected one, and a waiting deploy can be taken down.
func TestStopFirstWaitingDeployIsTakenOverAndTakenDown(t *testing.T) {
	x := stopFirstGateway(t)
	missing := "docker.io/library/nginx@sha256:" + strings.Repeat("b", 64)
	x.deploy("gw-web-2", missing, "two")
	x.waitsFor(missing)
	time.Sleep(8 * time.Second)
	x.unbroken()
	x.deploy("gw-web-3", "docker.io/library/nginx@sha256:"+strings.Repeat("a", 64), "three")
	x.replaced("three")
	gone := "docker.io/library/nginx@sha256:" + strings.Repeat("c", 64)
	x.deploy("gw-web-4", gone, "four")
	x.waitsFor(gone)
	apps, err := x.c.Policy.Apps(x.state())
	if err != nil {
		t.Fatal(err)
	}
	// The app's own reports move its revision, so each try names the one it
	// has now.
	try := 0
	x.c.Wait("down accepted", func() bool {
		apps, err = x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		record := apps.Records()[0]
		try++
		code, err := x.c.Try(0, fmt.Sprintf("down-web-%d", try), "down-app", record.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down-web"})
		return err == nil && code == state.Applied
	})
	x.c.Wait("the app is down", func() bool { return len(x.containers()) == 0 })
}

// A slow pull lengthens the wait, not the outage: the original answers until
// the image is there.
func TestStopFirstKeepsServingDuringASlowPull(t *testing.T) {
	x := stopFirstGateway(t)
	slow := "docker.io/library/nginx@sha256:" + strings.Repeat("d", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	x.c.Nodes[0].Engine.Publish(cfg, slow)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	x.c.Nodes[0].Engine.SetPullStream(func(ref string, send func(id, status string, current, total int64)) {
		if ref == slow {
			send("layer1", "Downloading", 1<<20, 4<<20)
			<-release
		}
	})
	original := x.containers()
	x.deploy("gw-web-slow", slow, "slow")
	time.Sleep(15 * time.Second)
	if now := x.containers(); len(now) != 1 || now[0] != original[0] {
		t.Fatal("the original was touched during the pull", original, now)
	}
	x.unbroken()
	lines := strings.Join(x.waiting(), "\n")
	// The numbers come with the server's next report.
	for i := 0; i < 30 && !strings.Contains(lines, "1 of 4 MiB, 0 of 1 layers"); i++ {
		time.Sleep(time.Second)
		lines = strings.Join(x.waiting(), "\n")
	}
	if !strings.Contains(lines, "(it is getting it") || !strings.Contains(lines, "1 of 4 MiB, 0 of 1 layers") {
		t.Error("app show does not say how far the server is with the image:", lines)
	}
	free()
	x.replaced("slow")
}

type stopFirst struct {
	t    *testing.T
	c    *Cluster
	host string
	stop []func()
	mu   sync.Mutex
	// failed collects the requests that were not answered 200.
	failed []string
	done   chan struct{}
	wg     sync.WaitGroup
}

func stopFirstGateway(t *testing.T) *stopFirst {
	t.Helper()
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	ids := ServerIDs(2)
	c := NewIsolatedIDs(t, ctx, ids, Gateway(ids[1]))
	host, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateways-node-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: c.Nodes[1].ID, External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	rawDomain, err := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "domain-web.example", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "web.example", Value: rawDomain}}})
	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	gatewayApp(t, c, "web.example")
	x := &stopFirst{t: t, c: c, host: host, done: make(chan struct{})}
	t.Cleanup(func() {
		close(x.done)
		x.wg.Wait()
		for _, stop := range x.stop {
			stop()
		}
	})
	x.serve(x.containers()[0], "one")
	c.Wait("the gateway serves web.example", func() bool { code, _ := x.request(); return code == http.StatusOK })
	x.wg.Add(1)
	go func() {
		defer x.wg.Done()
		for {
			select {
			case <-x.done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if code, body := x.request(); code != http.StatusOK {
				x.mu.Lock()
				x.failed = append(x.failed, time.Now().Format("15:04:05.000")+" "+body)
				x.mu.Unlock()
			}
		}
	}()
	// The address is pinned by a first redeploy, which still runs beside.
	x.deploy("gw-web-pinned", "docker.io/library/nginx@sha256:"+strings.Repeat("a", 64), "one")
	x.replaced("one")
	x.forget()
	return x
}

func (x *stopFirst) forget() {
	x.mu.Lock()
	x.failed = nil
	x.mu.Unlock()
}

// unbroken fails the test when a request was not answered so far.
func (x *stopFirst) unbroken() {
	x.t.Helper()
	if failed := x.failures(); len(failed) != 0 {
		x.t.Fatalf("%d requests failed while the deploy waited: %v", len(failed), failed[:min(len(failed), 10)])
	}
}

func (x *stopFirst) containers() []string {
	return x.c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
}

func (x *stopFirst) failures() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.failed...)
}

func (x *stopFirst) request() (int, string) {
	req, _ := http.NewRequest(http.MethodGet, "http://"+x.host+"/", nil)
	req.Host = "web.example"
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return 0, err.Error()
	}
	raw, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return res.StatusCode, string(raw)
}

func (x *stopFirst) serve(ref, body string) {
	x.c.Wait("a responder in the container of "+body, func() bool {
		stop, err := x.c.Nodes[0].Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				_, _ = w.Write([]byte(body))
			}
		}))
		if err != nil {
			return false
		}
		x.stop = append(x.stop, stop)
		return true
	})
}

// deploy keeps the web service's address, which two containers cannot hold at
// once, so the replacement stops the running one first.
func (x *stopFirst) deploy(id, image, mode string) {
	x.t.Helper()
	gatewayDeployAt(x.t, x.c, id, "web.example", image, mode, "{ipv4_address: 10.199.1.20}")
}

// waitsFor waits until app show says the original stays because the server
// cannot pull image, and checks that it still serves.
func (x *stopFirst) waitsFor(image string) {
	x.t.Helper()
	original := x.containers()
	var seen []string
	x.c.Wait("the deploy waits for "+image[len(image)-8:], func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			x.t.Fatal(err)
		}
		catalog, err := x.c.Policy.Catalog(x.state())
		if err != nil {
			x.t.Fatal(err)
		}
		view, err := apps.Operation(catalog, "u-admin", "shop", control.AppOperationRequest{App: "web", ID: apps.Records()[0].Operation.ID})
		if err != nil {
			return false
		}
		seen = view.Waiting
		client, session := x.c.AdminSession()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		reply, err := client.AppOperation(ctx, x.c.Peer(0), session, "shop", control.AppOperationRequest{App: "web", ID: apps.Records()[0].Operation.ID})
		if err == nil {
			seen = reply.Operation.Waiting
		}
		return strings.Contains(strings.Join(seen, "\n"), "cannot pull "+image)
	})
	x.t.Log("waiting:", strings.Join(seen, " | "))
	if now := x.containers(); len(now) != 1 || len(original) != 1 || now[0] != original[0] {
		x.t.Fatal("the original was touched while waiting", original, now)
	}
}

// replaced waits for the new container, gives it a responder and waits until
// the deploy succeeds with it.
func (x *stopFirst) replaced(body string) {
	x.t.Helper()
	before := x.containers()
	var next string
	x.c.Wait("the replacement of "+body, func() bool {
		now := x.containers()
		if len(now) == 1 && (len(before) != 1 || now[0] != before[0]) {
			next = now[0]
		}
		return next != ""
	})
	x.serve(next, body)
	x.c.Wait("the deploy of "+body+" succeeds", func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			x.t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		code, got := x.request()
		return e.Status() == "Succeeded" && code == http.StatusOK && got == body
	})
}

// state is node-0's applied state, whichever node leads.
func (x *stopFirst) state() state.State {
	view, err := x.c.Nodes[0].Runtime.Engine().Read(context.Background(), false)
	if err != nil {
		x.t.Fatal(err)
	}
	return view.State
}

// restartOwner restarts the daemon of the node that runs the app, which is
// also the leader.
func (x *stopFirst) restartOwner() {
	x.t.Helper()
	n := x.c.Nodes[0]
	if err := n.Runtime.Close(); err != nil {
		x.t.Fatal(err)
	}
	_ = os.Remove(n.Socket)
	var err error
	if n.Runtime, err = app.Open(n.Config); err != nil {
		x.t.Fatal(err)
	}
	// The fake engine reconnects to the engine socket by itself.
	if err = n.Runtime.Mesh.ListenUnix(n.Socket); err != nil {
		x.t.Fatal(err)
	}
	if _, ok := listenEngine(n.Runtime, filepath.Dir(n.Socket)); !ok {
		x.t.Fatal("engine socket")
	}
	x.c.register(n)
}
