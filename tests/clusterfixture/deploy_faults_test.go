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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// The servers of the production-shaped app: ids as installed servers have,
// most starting with a digit. Server 0 only holds the control plane (it runs
// in the test process), 1 and 2 run tasks and 3 takes ingress without being a
// member of the app's network.
var prodIDs = []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125", "4c0d1f7a9b35e862"}

// secondID is a second gateway-only node.
const secondID = "7b2e9c14a0d35f81"

var prodHosts = []string{"api.example", "my.example", "ws.example"}

// prod is the running cluster the app lives on.
type prod struct {
	t    *testing.T
	c    *Cluster
	host string

	// tick runs on the test's goroutine while a deploy is awaited.
	tick func()
	ctx  context.Context
	step string // the deploy under way, guarded by mu

	mu      sync.Mutex
	serving map[string]func()
	bad     map[string]int
	// outages is the hosts that may answer an error for now, guarded by mu.
	outages map[string]*outage
}

// outage is the time a host may be without an answer: from its only server
// stopping until it serves again, and no longer than outageBound after that
// server is started.
type outage struct {
	from, started, served time.Time
}

// outageBound covers a restarted sfcd taking its containers up and the gateway
// finding them again; the away cases log what it takes.
const outageBound = 45 * time.Second

// excused reports whether an error answer of host at now is its outage's.
func (p *prod) excused(host string, code int, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.outages[host]
	if o == nil || now.Before(o.from) || !o.served.IsZero() {
		return false
	}
	if code == 200 {
		if !o.started.IsZero() {
			o.served = now
			p.t.Logf("== %s served again %s after its server was started", host, now.Sub(o.started).Round(time.Second))
		}
		return false
	}
	return (code == 502 || code == 503) && (o.started.IsZero() || now.Sub(o.started) <= outageBound)
}

// without leaves one part of the configuration out, to find which part a
// failure needs (SFC_DEPLOY_WITHOUT=dns,volume).
func without(part string) bool {
	return slices.Contains(strings.Split(os.Getenv("SFC_DEPLOY_WITHOUT"), ","), part)
}

// deployLimit is how long one deploy may take on a loaded machine.
const deployLimit = 240 * time.Second

// shape is one version of the app.
type shape struct {
	// Image picks the image of every service.
	Image string
	// Moved serves api.example from server-m and ws.example from rt-gateway-m.
	Moved bool
	// Extra adds a service that is not reached from outside.
	Extra bool
	// Second adds a line for second.example on the gateway of node 1.
	Second  bool
	NoFirst bool // drop the first gateway's routes
	// ServerGateway puts the second.example line on node 1, which runs tasks.
	ServerGateway bool
	// Env sets MODE in every service.
	Env string
	// ShellImage picks another image for shell alone.
	ShellImage string
	// Unrouted leaves out the ws.example line.
	Unrouted bool
	// Stuck names a service whose new containers never answer.
	Stuck string
}

func imageRef(c string) string { return "docker.io/library/nginx@sha256:" + strings.Repeat(c, 64) }

func (p *prod) document(s shape) string {
	id := func(i int) string { return prodIDs[i] }
	at := func(i int) string { return "node: \"" + id(i) + "\"" }
	both := "nodes: [\"" + id(1) + "\", \"" + id(2) + "\"]"
	svc := func(name, place, extra string, ready bool) string {
		image := s.Image
		if name == "shell" && s.ShellImage != "" {
			image = s.ShellImage
		}
		if name == s.Stuck {
			extra += "    environment: {STUCK: \"1\"}\n"
		}
		if s.Env != "" {
			extra += "    environment: {MODE: \"" + s.Env + "\"}\n"
		}
		r := ""
		if ready {
			r = ", ready: {http: /readyz, port: 8080}"
		}
		return "  " + name + ":\n    image: " + imageRef(image) + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {" + place + r + "}\n" + extra
	}
	dep := "    depends_on: {migrate: {condition: service_completed_successfully}}\n"
	server, gateway := "server", "rt-gateway"
	if s.Moved {
		server, gateway = "server-m", "rt-gateway-m"
	}
	d := "name: web\nx-sfc:\n  ingress:\n"
	routes := [][2]string{{prodHosts[0], server}, {prodHosts[1], "shell"}, {prodHosts[2], gateway}}
	if s.Unrouted {
		routes = routes[:2]
	}
	if s.NoFirst {
		routes = nil
	}
	for _, l := range routes {
		d += "  - node: \"" + id(3) + "\"\n    host: " + l[0] + "\n    service: " + l[1] + "\n    port: 8080\n    health: /readyz\n"
	}
	if s.ServerGateway {
		d += "  - node: \"" + id(1) + "\"\n    host: " + secondHost + "\n    service: shell\n    port: 8080\n    health: /readyz\n"
	}
	if s.Second {
		d += "  - node: \"" + secondID + "\"\n    host: " + secondHost + "\n    service: shell\n    port: 8080\n    health: /readyz\n"
	}
	d += "services:\n" + svc("migrate", at(1), "", false) + svc("shell", at(2), "", true)
	d += svc(server, at(1), dep, true) + svc(gateway, both, "", true)
	vol := "    volumes: [{type: volume, source: data, target: /data}]\n"
	if without("volume") {
		vol = ""
	}
	d += svc("scheduler", at(2), vol+dep, true)
	if s.Extra {
		d += svc("extra", at(2), "", true)
	}
	d += "networks:\n  app: {external: true, name: lan}\n"
	if without("volume") {
		return d
	}
	return d + "volumes:\n  data:\n    x-sfc: {" + at(2) + ", uid: 10001, gid: 10001, mode: \"0750\"}\n"
}

// newProd starts the cluster and sets up tenant shop, its network, the
// domains and the gateway.
func newProd(t *testing.T, ctx context.Context, more ...Option) *prod {
	t.Helper()
	opts := append([]Option{Gateway(prodIDs[3])}, more...)
	if os.Getenv("SFC_DEPLOY_DEBUG") != "" {
		opts = append(opts, func(n *Node) {
			n.Config.Diagnostics = config.Diagnostics{Enabled: true, Debug: []string{"all"}}
		})
	}
	ids := prodIDs
	if len(more) != 0 {
		ids = append(slices.Clone(prodIDs), secondID)
	}
	c := NewIsolatedIDs(t, ctx, ids, opts...)
	p := &prod{ctx: ctx, t: t, c: c, serving: map[string]func(){}, bad: map[string]int{}}
	p.host, _, _ = net.SplitHostPort(c.Nodes[3].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(p.host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: p.host + ":80"}}}
	c.Change(0, "gateways", "set-node-gateways", 0, control.NodeGatewaysChange{Node: prodIDs[3], External: &external})
	for _, d := range prodHosts {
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
	members := []string{prodIDs[1], prodIDs[2]}
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, members))
	for _, scope := range []string{"", "shop"} {
		for _, n := range members {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 32, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20, MaxIngressInstances: 8, MaxIngressListeners: 16, MaxIngressRequests: 1024, MaxIngressConnections: 1024, IngressBufferBytes: 64 << 20})
		}
	}
	resources, _ := c.Policy.Resources(c.State())
	var lan []tenancy.TUNNode
	for i, n := range members {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
	if !without("dns") {
		c.Change(0, "shop-dns", "configure-network-dns", c.State().Object(services.ManagedDNSKey("shop", "lan")).Revision, services.ManagedDNSDefinition{Schema: 1, Tenant: "shop", Network: "lan", Policy: services.ManagedDNSPolicy{Enabled: true, Upstreams: []netip.AddrPort{}, Zone: "lan.sfc.test.", TTL: 10, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, MaxQueries: 64, MaxCacheEntries: 64, MaxResponseBytes: 4096, MaxConnections: 16, RequestTimeoutMS: 5000}})
	}
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	for _, n := range c.Nodes {
		for _, image := range []string{"a", "b", "c"} {
			n.Engine.Publish(cfg, imageRef(image))
		}
	}
	p.behave()
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(10 * time.Second)
	return p
}

// behave is the containers' programs: migrate exits 0, every other service
// answers on port 8080 with its own name.
func (p *prod) behave() {
	done, over := make(chan struct{}), make(chan struct{})
	p.t.Cleanup(func() {
		close(done)
		<-over
	})
	go func() {
		defer close(over)
		for {
			select {
			case <-done:
				for _, stop := range p.serving {
					stop()
				}
				return
			case <-time.After(100 * time.Millisecond):
			}
			for ni, n := range p.c.Nodes {
				running := n.Engine.Running()
				for _, name := range []string{"migrate", "shell", "server", "server-m", "rt-gateway", "rt-gateway-m", "scheduler", "extra"} {
					base := "workload/task/shop/web/" + name
					for _, key := range []string{base, base + "/" + prodIDs[min(ni, len(prodIDs)-1)] + "/r1"} {
						for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": key}) {
							if p.serving[id] != nil || !slices.Contains(running, id) || slices.Contains(n.Engine.Env(id), "STUCK=1") {
								continue
							}
							if name == "migrate" {
								if n.Engine.Exit(id, 0) == nil {
									p.serving[id] = func() {}
								}
								continue
							}
							if stop, err := n.Engine.Serve(id, ":8080", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(name)) })); err == nil {
								p.serving[id] = stop
							}
						}
					}
				}
			}
		}
	}()
}

func (p *prod) get(host string) (int, string) {
	req, _ := http.NewRequest(http.MethodGet, "http://"+p.host+"/", nil)
	req.Host = host
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 200))
	return res.StatusCode, string(raw)
}

// watch asks every host until the returned function is called, counting the
// answers that are not 200.
func (p *prod) watch() (stop func()) {
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		down := map[string]bool{}
		for {
			for _, h := range prodHosts {
				code, body := p.get(h)
				if !p.excused(h, code, time.Now()) && code != 200 {
					p.mu.Lock()
					p.bad[fmt.Sprintf("during %s: %s %d %.60s", p.step, h, code, body)]++
					p.mu.Unlock()
				}
				if down[h] != (code != 200) {
					down[h] = code != 200
					p.t.Logf("GAP %s %s %d %.40s containers %s", time.Now().Format("15:04:05.000"), h, code, body, p.containers(h))
				}
			}
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	return func() { close(done); <-over }
}

func (p *prod) answersAll(when string) {
	p.t.Helper()
	for _, h := range prodHosts {
		code, body := 0, ""
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if code, body = p.get(h); code == 200 {
				break
			}
		}
		if code != 200 {
			p.t.Errorf("%s: %s answers %d %s", when, h, code, body)
		}
	}
}

// deploy uploads and begins one version and waits until the operation ends.
// It returns the operation's status, or what it was still in after limit.
func (p *prod) deploy(id string, s shape, limit time.Duration) string {
	t, c := p.t, p.c
	t.Helper()
	p.mu.Lock()
	p.step = id
	p.mu.Unlock()
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(p.document(s)), Deployment: "prod"})
	c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
	var code state.Code
	var err error
	for try := 0; try < 200; try++ {
		apps, aerr := c.Policy.Apps(c.State())
		if aerr != nil {
			t.Fatal(aerr)
		}
		expected := uint64(0)
		if r := apps.Records(); len(r) == 1 {
			expected, begin.Target = r[0].Revision, r[0].BeginTarget
		} else {
			target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
			begin.Target = &target
		}
		if code, err = c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin); err == nil && code == state.Applied {
			return p.settle(id, limit)
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Sprintf("%s not accepted: code=%v err=%v", id, code, err)
}

func (p *prod) settle(id string, limit time.Duration) string {
	p.t.Helper()
	status := ""
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if p.tick != nil {
			p.tick()
		}
		// Node 0's own applied state: it stays readable when a fault moves the
		// leadership away.
		view, err := p.c.Nodes[0].Runtime.Engine().Read(p.ctx, false)
		if err != nil {
			continue
		}
		apps, _ := p.c.Policy.Apps(view.State)
		for _, r := range apps.Records() {
			status = r.Operation.ID + " " + r.Operation.Status
		}
		if status == id+" Succeeded" || status == id+" Failed" {
			break
		}
	}
	p.t.Logf("== %s", status)
	return status
}

// report prints where the app stands, for a deploy that did not succeed.
func (p *prod) report() {
	apps, _ := p.c.Policy.Apps(p.c.State())
	for _, r := range apps.Records() {
		raw, _ := json.Marshal(r.Operation)
		p.t.Log("operation:", string(raw))
		ret, _ := json.Marshal(r.Retirement)
		p.t.Log("retirement:", string(ret))
	}
	for ni, n := range p.c.Nodes {
		running := n.Engine.Running()
		for _, id := range n.Engine.Containers(nil) {
			p.t.Logf("node %d container %.12s running=%v serving=%v %s", ni, id, slices.Contains(running, id), p.serving[id] != nil, n.Engine.Label(id, "org.sfc.key"))
		}
	}
}

// down removes the app and waits until the app's revision is at rest, which a
// later plan binds.
func (p *prod) down(id string) {
	p.t.Helper()
	apps, _ := p.c.Policy.Apps(p.c.State())
	if code, err := p.c.Try(0, id, "down-app", apps.Records()[0].Revision, control.AppDown{Tenant: "shop", App: "web", Operation: id}); err != nil || code != state.Applied {
		p.t.Fatal("down", code, err)
	}
	// The next plan binds the app's revision: wait for the retirement to end.
	started := time.Now()
	for end := started.Add(5 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if p.tick != nil {
			p.tick()
		}
		a, _ := p.c.Policy.Apps(p.c.State())
		r := a.Records()
		if len(r) == 1 && r[0].Retirement != nil && r[0].Retirement.Status == "Retired" {
			break
		}
		if time.Now().After(end) {
			p.report()
			p.t.Fatal(id, " did not retire")
		}
	}
	p.t.Logf("TIME %s %s", id, time.Since(started).Round(100*time.Millisecond))
}

// TestProductionShapedDeploys runs the whole life of the app without a fault:
// deploy, new images, routes moved, a service added and removed, down and
// deploy again. Set SFC_DEPLOY_FAULTS to run it (it takes minutes).
func TestProductionShapedDeploys(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	step := func(id string, s shape) {
		t.Helper()
		started := time.Now()
		if got := p.deploy(id, s, 90*time.Second); got != id+" Succeeded" {
			p.report()
			t.Fatal(id, ": ", got)
		}
		t.Logf("TIME %s %s", id, time.Since(started).Round(100*time.Millisecond))
		p.answersAll(id)
	}
	step("first", shape{Image: "a"})
	stop := p.watch()
	step("images", shape{Image: "b"})
	if os.Getenv("SFC_DEPLOY_STOP_AFTER") == "images" {
		return
	}
	step("moved", shape{Image: "b", Moved: true})
	step("added", shape{Image: "b", Moved: true, Extra: true})
	step("removed", shape{Image: "b", Moved: true})
	stop()
	for k, v := range p.bad {
		t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
	p.down("down")
	step("again", shape{Image: "b", Moved: true})
}

// containers lists, per node, the containers of the service a host routes to
// and whether each runs.
func (p *prod) containers(host string) string {
	service := map[string]string{prodHosts[0]: "server", prodHosts[1]: "shell", prodHosts[2]: "rt-gateway"}[host]
	out := ""
	for ni, n := range p.c.Nodes {
		if n.Engine == nil {
			continue
		}
		running := n.Engine.Running()
		for _, base := range []string{service, service + "-m"} {
			key := "workload/task/shop/web/" + base
			for _, k := range []string{key, key + "/" + prodIDs[ni] + "/r1"} {
				for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": k}) {
					out += fmt.Sprintf("[node%d %s %.8s running=%t]", ni, base, id, slices.Contains(running, id))
				}
			}
		}
	}
	return out
}
