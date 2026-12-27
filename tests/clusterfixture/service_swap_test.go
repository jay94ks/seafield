// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// deployApp uploads doc and begins it, again while the app is still busy.
func deployApp(t *testing.T, c *Cluster, id, doc string) state.Code {
	t.Helper()
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
	c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
	var last state.Code
	for try := 0; try < 8; try++ {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		expected := uint64(0)
		if r := apps.Records(); len(r) == 1 {
			expected = r[0].Revision
		} else {
			target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
			begin.Target = &target
		}
		code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
		last = code
		if err == nil && code == state.Applied {
			return code
		}
		time.Sleep(300 * time.Millisecond)
	}
	return last
}

// swap is a three node cluster with one gateway and an app whose web front
// can move from the service platform to the service shell.
type swap struct {
	t      *testing.T
	c      *Cluster
	a, b   string
	doc    func(front, image string, cross bool) string
	img    func(ch string) string
	get    func(host string) (int, string)
	key    func(service string) map[string]string
	deploy func(id, document string)
	mu     *sync.Mutex
	// hold names a service whose containers started from now on never answer.
	hold  *string
	watch func(on bool)
	// check fails on any watched request that was not answered.
	check func()
}

// newSwap deploys the app with platform in front; cross makes its second
// node depend on the first one, which a later deploy can only drop alone.
func newSwap(t *testing.T, cross bool, extra ...string) swap {
	t.Helper()
	return newSwapOn(t, "node-0", "node-1", cross, extra...)
}

// newSwapOn is newSwap with the app's services on home and its scheduler on
// other, both of the tenant's nodes.
func newSwapOn(t *testing.T, home, other string, cross bool, extra ...string) swap {
	t.Helper()
	return newSwapWith(t, nil, home, other, cross, extra...)
}

// newSwapWith is newSwapOn with more options for the cluster's nodes.
func newSwapWith(t *testing.T, options []Option, home, other string, cross bool, extra ...string) swap {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	c := NewIsolated(t, ctx, 3, append([]Option{Gateway("node-2")}, options...)...)
	host, _, _ := net.SplitHostPort(c.Nodes[2].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateways-node-2", "set-node-gateways", 0, control.NodeGatewaysChange{Node: "node-2", External: &external})
	for _, d := range []string{"api.example", "my.example", "ws.example"} {
		book, err := c.Policy.IngressTree(c.State())
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
		c.Change(0, "domain-"+d, control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: d, Value: raw}}})
	}
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, _ := c.Policy.Catalog(c.State())
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{"node-0", "node-1"}))
	for _, scope := range []string{"", "shop"} {
		for _, n := range []string{"node-0", "node-1"} {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
		}
	}
	resources, _ := c.Policy.Resources(c.State())
	var lan []tenancy.TUNNode
	for i, n := range []string{"node-0", "node-1"} {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
	img := func(ch string) string {
		ref := "docker.io/library/nginx@sha256:" + strings.Repeat(ch, 64)
		var cfg dockerspec.DockerOCIImage
		cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web", ch}
		for _, n := range c.Nodes {
			n.Engine.Publish(cfg, ref)
		}
		return ref
	}
	a, b := img("a"), img("b")
	svc := func(name, node, image, extra string) string {
		ready := ", ready: {http: /readyz, port: 8080}"
		if name == "migrate" {
			ready = ""
		}
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + node + ready + "}\n" + extra
	}
	dep := "    depends_on: {migrate: {condition: service_completed_successfully}}\n"
	doc := func(front, image string, cross bool) string {
		s := "name: web\nx-sfc:\n  ingress:\n"
		for _, l := range [][2]string{{"api.example", "server"}, {"my.example", front}} {
			s += "  - node: node-2\n    host: " + l[0] + "\n    service: " + l[1] + "\n    port: 8080\n    health: /readyz\n"
		}
		s += "services:\n" + svc("migrate", home, image, "") + svc("server", home, image, dep) + svc(front, home, image, "")
		for _, name := range extra {
			if name != front {
				s += svc(name, home, image, "")
			}
		}
		if cross {
			s += svc("scheduler", other, image, dep)
		} else {
			s += svc("scheduler", other, image, "")
		}
		return s + "networks:\n  app: {external: true, name: lan}\n"
	}
	key := func(s string) map[string]string {
		return map[string]string{"org.sfc.key": "workload/task/shop/web/" + s}
	}
	serving, muted := map[string]func(){}, map[string]bool{}
	var mu sync.Mutex
	hold := ""
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				for _, s := range serving {
					s()
				}
				return
			case <-time.After(150 * time.Millisecond):
			}
			for _, n := range c.Nodes {
				run := map[string]bool{}
				for _, r := range n.Engine.Running() {
					run[r] = true
				}
				for _, name := range []string{"migrate", "server", "platform", "scheduler", "shell", "side"} {
					for _, ref := range n.Engine.Containers(key(name)) {
						mu.Lock()
						skip := serving[ref] != nil || muted[ref] || !run[ref]
						if !skip && name == hold {
							muted[ref], skip = true, true
						}
						mu.Unlock()
						if skip {
							continue
						}
						if name == "migrate" {
							if n.Engine.Exit(ref, 0) == nil {
								serving[ref] = func() {}
							}
							continue
						}
						name := name
						if stop, err := n.Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(name)) })); err == nil {
							serving[ref] = stop
						}
					}
				}
			}
		}
	}()
	get := func(h string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.Host = h
		res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(raw)
	}
	// api.example keeps its service through every deploy; my.example moves to
	// another one.
	hosts := []string{"api.example", "my.example"}
	watching, bad, total := false, map[string]int{}, 0
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(40 * time.Millisecond):
			}
			mu.Lock()
			w := watching
			mu.Unlock()
			if !w {
				continue
			}
			for _, h := range hosts {
				code, body := get(h)
				mu.Lock()
				total++
				if code != 200 {
					bad[fmt.Sprintf("%s %d %.60s", h, code, body)]++
				}
				mu.Unlock()
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		wg.Wait()
	})
	settled := func(id string) {
		t.Helper()
		var status string
		// A node made late by an option takes longer for each step.
		wait := 40 * time.Second
		if len(options) != 0 {
			wait = 2 * time.Minute
		}
		for deadline := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range apps.Records() {
				status = r.Operation.ID + " " + r.Operation.Status
			}
			if status == id+" Succeeded" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("deploy %s did not finish: %s", id, status)
			}
		}
	}
	deploy := func(id, document string) {
		t.Helper()
		if code := deployApp(t, c, id, document); code != state.Applied {
			t.Fatal(id, code)
		}
		settled(id)
	}
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(12 * time.Second)
	deploy("d1", doc("platform", a, cross))
	c.Wait("both hosts answer", func() bool { x, _ := get("api.example"); y, _ := get("my.example"); return x == 200 && y == 200 })
	watch := func(on bool) {
		mu.Lock()
		watching = on
		mu.Unlock()
	}
	check := func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if total == 0 || len(bad) != 0 {
			t.Fatalf("requests %d, not answered %v", total, bad)
		}
	}
	return swap{t: t, c: c, a: a, b: b, doc: doc, img: img, get: get, key: key, deploy: deploy, mu: &mu, hold: &hold, watch: watch, check: check}
}

// A deploy that moves a routed host to another service keeps both hosts
// answering: the old service stays connectable until the new one serves. An
// owner whose daemon restarts inside that window has forgotten the old rows,
// and one request may be refused then.
func TestRouteMoveKeepsServing(t *testing.T) {
	s := newSwap(t, false)
	s.watch(true)
	s.deploy("d2", s.doc("shell", s.a, false))
	s.c.Wait("the new front answers", func() bool { code, body := s.get("my.example"); return code == 200 && body == "shell" })
	s.check()
}

// A dropped row stands only for a listener still on that gateway and a Task
// still committed at that generation, and not once the app is going down.
func TestDroppedRowStandsOnlyWhileTheAppKeepsIt(t *testing.T) {
	s := newSwap(t, false)
	const listener, task = "ingress/app/shop/web/http", "workload/task/shop/web/platform"
	s.mu.Lock()
	*s.hold = "shell"
	s.mu.Unlock()
	if code := deployApp(t, s.c, "d2", s.doc("shell", s.a, false)); code != state.Applied {
		t.Fatal(code)
	}
	stands := func(listener string, gateway [32]byte, generation uint64) bool {
		t.Helper()
		p, err := s.c.Policy.ProjectResources(s.c.State())
		if err != nil {
			t.Fatal(err)
		}
		return s.c.Policy.DroppedRowStands(s.c.State(), p, listener, gateway, task, generation)
	}
	p, err := s.c.Policy.ProjectResources(s.c.State())
	if err != nil {
		t.Fatal(err)
	}
	gateway, generation := p.Goals[listener].Goal.Owner, s.c.State().Object(task).Generation
	if !stands(listener, gateway, generation) {
		t.Fatal("the row of the running service does not stand")
	}
	if stands(listener+"x", gateway, generation) || stands(listener, [32]byte{1}, generation) || stands(listener, gateway, generation+1) {
		t.Fatal("a row stands for another listener, gateway or generation")
	}
	// The app's revision moves while it deploys: ask until one is taken.
	try := 0
	s.c.Wait("app down accepted", func() bool {
		apps, err := s.c.Policy.Apps(s.c.State())
		if err != nil {
			t.Fatal(err)
		}
		r := apps.Records()[0]
		try++
		code, err := s.c.Try(0, fmt.Sprintf("down-%d", try), "down-app", r.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: r.DownTarget})
		return err == nil && code == state.Applied
	})
	if stands(listener, gateway, generation) {
		t.Fatal("a row stands while the app goes down")
	}
}

// begin asks for a deploy and returns once it is accepted.
func (s swap) begin(id, document string) {
	s.t.Helper()
	if code := deployApp(s.t, s.c, id, document); code != state.Applied {
		s.t.Fatal(id, code)
	}
}

func (s swap) record() control.AppView {
	s.t.Helper()
	apps, err := s.c.Policy.Apps(s.c.State())
	if err != nil || len(apps.Records()) != 1 {
		s.t.Fatal(err)
	}
	return apps.Records()[0]
}

func (s swap) until(label string, within time.Duration, done func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(within); !done(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			r := s.record()
			s.t.Fatalf("%s: %s %s", label, r.Operation.ID, r.Operation.Status)
		}
	}
}

// stall begins a deploy to shell that waits in its first wave: the new server
// never answers, so the changed listener waits while the old containers serve.
func (s swap) stall(id string) {
	s.t.Helper()
	s.mu.Lock()
	*s.hold = "server"
	s.mu.Unlock()
	servers := func() (n int) {
		for _, node := range s.c.Nodes {
			n += len(node.Engine.Containers(s.key("server")))
		}
		return
	}
	before := servers()
	s.begin(id, s.doc("shell", s.b, false))
	s.c.Wait("new server started", func() bool { return servers() > before })
	time.Sleep(5 * time.Second)
}

func (s swap) release() {
	s.mu.Lock()
	*s.hold = ""
	s.mu.Unlock()
}

func (s swap) finished(id, front string) {
	s.t.Helper()
	s.until("deploy "+id+" did not finish", 60*time.Second, func() bool {
		r := s.record()
		return r.Operation.ID == id && r.Operation.Status == "Succeeded"
	})
	s.c.Wait("the new front answers", func() bool { code, body := s.get("my.example"); return code == 200 && body == front })
}

// A deploy after one that failed before the listener changed still gets the
// kept listener its new backends, though the failed deploy's plan no longer
// has the service the listener routes.
func TestServiceSwapAfterAFailedSwap(t *testing.T) {
	s := newSwap(t, false)
	s.watch(true)
	// An image that names no user is refused when its container is created.
	rootImage := "docker.io/library/nginx@sha256:" + strings.Repeat("c", 64)
	for _, n := range s.c.Nodes {
		var cfg dockerspec.DockerOCIImage
		cfg.Config.Cmd = []string{"/web"}
		n.Engine.Publish(cfg, rootImage)
	}
	broken := s.doc("shell", s.a, false)
	at := strings.Index(broken, "  shell:\n")
	broken = broken[:at] + strings.Replace(broken[at:], s.a, rootImage, 1)
	s.begin("d2", broken)
	s.until("the broken deploy did not fail", 90*time.Second, func() bool {
		r := s.record()
		return r.Operation.ID == "d2" && r.Operation.Status == "Failed"
	})
	if code, body := s.get("my.example"); code != 200 || body != "platform" {
		t.Fatal("the old front stopped answering", code, body)
	}
	s.begin("d3", s.doc("shell", s.b, false))
	s.finished("d3", "shell")
	s.check()
}

// A new deploy takes over one whose listener is waiting.
func TestTakeoverWhileTheListenerWaits(t *testing.T) {
	s := newSwap(t, false)
	s.watch(true)
	s.stall("d2")
	s.release()
	s.begin("d3", s.doc("shell", s.img("d"), false))
	s.finished("d3", "shell")
	s.check()
}

// app down while the listener waits removes the app.
func TestAppDownWhileTheListenerWaits(t *testing.T) {
	s := newSwap(t, false)
	s.stall("d2")
	r := s.record()
	s.c.Change(0, "down", "down-app", r.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: r.DownTarget})
	s.until("app down did not finish", 90*time.Second, func() bool {
		for _, n := range s.c.Nodes {
			if len(n.Engine.Running()) != 0 {
				return false
			}
		}
		return true
	})
	if code, _ := s.get("api.example"); code == 200 {
		t.Fatal("still answering after app down")
	}
}

// down asks for app down through node i.
func (s swap) down(i int) {
	s.t.Helper()
	r := s.record()
	code, err := s.c.Try(i, "down", "down-app", r.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: r.DownTarget})
	if err != nil || code != state.Applied {
		s.t.Fatal("down", code, err)
	}
}

// gone waits until the app has no running container and no host of it
// answers.
func (s swap) gone() {
	s.t.Helper()
	s.until("app down did not finish", 2*time.Minute, func() bool {
		for _, n := range s.c.Nodes {
			if len(n.Engine.Running()) != 0 {
				return false
			}
		}
		apps, err := s.c.Policy.Apps(s.c.State())
		if err != nil {
			return false
		}
		for _, r := range apps.Records() {
			if r.Operation.Status != "Retired" {
				return false
			}
		}
		code, _ := s.get("api.example")
		return code != 200
	})
}

// app down while the listener waits and the gateway's sfcd is stopped
// removes the app once sfcd runs again.
func TestAppDownWithTheGatewayDaemonStopped(t *testing.T) {
	s := newSwap(t, false)
	s.stall("d2")
	if err := s.c.StopDaemon(2); err != nil {
		t.Fatal(err)
	}
	s.down(0)
	time.Sleep(10 * time.Second)
	if err := s.c.StartDaemon(2); err != nil {
		t.Fatal(err)
	}
	s.gone()
}

// app down while the listener waits removes the app although the leader
// changes before it ends.
func TestAppDownAcrossALeaderChange(t *testing.T) {
	s := newSwap(t, false)
	s.stall("d2")
	leader := s.c.Nodes[0].Runtime
	peer, ok := leader.Mesh.Peer(sfcp.Identity(s.c.Nodes[1].Key))
	if !ok {
		t.Fatal("node-1 is not a peer")
	}
	s.down(0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := leader.Engine().TransferLeadership(ctx, peer.ID, peer.Endpoint); err != nil {
		t.Fatal(err)
	}
	s.c.Wait("node-0 gives up the lead", func() bool { return !leader.Engine().IsLeader() })
	s.gone()
}

// The gateway node restarts while the listener waits: both hosts answer
// again before the deploy goes on.
func TestGatewayRestartWhileTheListenerWaits(t *testing.T) {
	s := newSwap(t, false)
	s.stall("d2")
	if err := s.c.Restart(2); err != nil {
		t.Fatal(err)
	}
	s.until("the hosts did not come back", 60*time.Second, func() bool {
		x, _ := s.get("api.example")
		y, front := s.get("my.example")
		return x == 200 && y == 200 && front == "platform"
	})
	if status := s.record().Operation.Status; status == "Succeeded" || status == "Failed" {
		t.Fatal("the deploy went on: " + status)
	}
	s.watch(true)
	s.release()
	s.begin("d3", s.doc("shell", s.img("d"), false))
	s.finished("d3", "shell")
	s.check()
}

// A deploy that removes a routed service, adds another and changes the image
// of the rest finishes, and the host whose service stays keeps answering: the
// listener changes in the same deploy as the containers behind it.
func TestServiceSwapKeepsServing(t *testing.T) {
	s := newSwap(t, true)
	s.watch(true)
	s.deploy("d2", s.doc("platform", s.a, false))
	s.deploy("d3", s.doc("shell", s.b, false))
	s.c.Wait("the new front answers", func() bool { code, body := s.get("my.example"); return code == 200 && body == "shell" })
	s.check()
}

// A deploy that takes a route away, leaves its service and changes the images
// finishes, and the route that stays keeps answering.
func TestRemovedRouteWithNewImagesKeepsServing(t *testing.T) {
	s := newSwap(t, false)
	stop, stopped := make(chan struct{}), make(chan []string)
	go func() {
		var bad []string
		for {
			select {
			case <-stop:
				stopped <- bad
				return
			case <-time.After(40 * time.Millisecond):
			}
			if code, body := s.get("api.example"); code != 200 {
				bad = append(bad, fmt.Sprintf("%d %.60s", code, body))
			}
		}
	}()
	line := "  - node: node-2\n    host: my.example\n    service: platform\n    port: 8080\n    health: /readyz\n"
	document := s.doc("platform", s.b, false)
	if !strings.Contains(document, line) {
		t.Fatal("the route to remove is not in the document")
	}
	s.begin("d2", strings.Replace(document, line, "", 1))
	s.until("the deploy did not finish", 90*time.Second, func() bool {
		r := s.record()
		return r.Operation.ID == "d2" && r.Operation.Status == "Succeeded"
	})
	close(stop)
	if bad := <-stopped; len(bad) != 0 {
		t.Fatal("api.example was not answered", len(bad), bad[0])
	}
}

// A route moves to another running service while every service gets a new
// image, and both hosts keep answering.
func TestRouteMoveWithNewImagesKeepsServing(t *testing.T) {
	routeMoveWithNewImages(t, false)
}

// The same with a volume on one service of the node, which the plan stops in a
// wave of its own after the others have surged.
func TestSplitWaveWithAChangedListener(t *testing.T) {
	routeMoveWithNewImages(t, true)
}

func routeMoveWithNewImages(t *testing.T, volume bool) {
	s := newSwap(t, false, "platform", "shell", "side")
	document := func(front, image string) string {
		d := s.doc(front, image, false)
		if !volume {
			return d
		}
		at := strings.Index(d, "  side:\n")
		block := strings.Replace(d[at:], "    networks: {app: {}}\n", "    networks: {app: {}}\n    volumes: [data:/data]\n", 1)
		return d[:at] + block + "volumes:\n  data: {x-sfc: {node: node-0, uid: 10001, gid: 10001, mode: \"0750\"}}\n"
	}
	finish := func(id, what string) string {
		var waves string
		s.until(what, 3*time.Minute, func() bool {
			r := s.record()
			if x := r.Replacement; x != nil {
				waves = fmt.Sprintf("%+v", *x)
			}
			return r.Operation.ID == id && r.Operation.Status == "Succeeded"
		})
		return waves
	}
	if volume {
		s.begin("d2", document("platform", s.a))
		finish("d2", "the volume was not added")
		s.c.Wait("both hosts answer", func() bool { x, _ := s.get("api.example"); y, _ := s.get("my.example"); return x == 200 && y == 200 })
	}
	s.watch(true)
	s.begin("d3", document("shell", s.b))
	if waves := finish("d3", "the deploy did not finish"); volume && !strings.Contains(waves, "Waves:3 ") {
		t.Fatal("the node was not split into two waves: " + waves)
	}
	s.c.Wait("the new front answers", func() bool { code, body := s.get("my.example"); return code == 200 && body == "shell" })
	s.check()
}

// The node that holds a routed service restarts its daemon, saying so when
// its connection ends: the gateway holds the requests meanwhile and answers
// them when the node is back, none with 503.
func TestRestartOfTheOwnerNodeLosesNoRequest(t *testing.T) {
	s := newSwapOn(t, "node-1", "node-0", false)
	s.watch(true)
	time.Sleep(time.Second)
	if err := s.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	s.c.Wait("both hosts answer", func() bool { x, _ := s.get("api.example"); y, _ := s.get("my.example"); return x == 200 && y == 200 })
	time.Sleep(time.Second)
	s.watch(false)
	s.check()
}
