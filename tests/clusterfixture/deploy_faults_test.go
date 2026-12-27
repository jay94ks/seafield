// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	// secrets gives the app a Vault secret.
	secrets bool
	// doc writes the app.yaml of a version; document when nil.
	doc func(shape) string
	// artifact is the plan uploaded last.
	artifact []byte
	// gateway is how the app's first routes name their node: an id or a name.
	gateway string
	t       *testing.T
	c       *Cluster
	host    string

	// tick runs on the test's goroutine while a deploy is awaited.
	tick func()
	ctx  context.Context
	step string // the deploy under way, guarded by mu

	mu      sync.Mutex
	serving map[string]func()
	// restarts is set once a container was restarted: its server ended
	// with the old start, so every running container is served again (a
	// server still listening keeps its port).
	restarts atomic.Bool
	bad      map[string]int
	// sick is the server whose containers answer 503, -1 for none; guarded
	// by mu.
	sick int
	// hits counts the requests for / each replica answered; guarded by mu.
	hits map[string]int
	// outages is the hosts that may answer an error for now, guarded by mu.
	outages map[string]*outage
	// sources are the stored scripts of the next document, by name.
	sources map[string]checker.SourceFact
	// refuseAfter, when set, gives up on a refused deploy after that many
	// tries.
	refuseAfter int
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
	// The listener holds a request for a service whose server said it stops,
	// longer than this client waits.
	if code == 0 && now.Sub(o.from) <= heldAtStop {
		return true
	}
	return (code == 502 || code == 503) && (o.started.IsZero() || now.Sub(o.started) <= outageBound)
}

// without leaves one part of the configuration out, to find which part a
// failure needs (SFC_DEPLOY_WITHOUT=dns,volume).
func without(part string) bool {
	return slices.Contains(strings.Split(os.Getenv("SFC_DEPLOY_WITHOUT"), ","), part)
}

// heldAtStop is how long after a server stops a request may time out: the
// listener holds it up to 10 s and this client gives it 3 s.
const heldAtStop = 13 * time.Second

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
	Second bool
	// SecondService is what the second.example line on the other gateway
	// serves; shell when empty.
	SecondService string
	NoFirst       bool // drop the first gateway's routes
	// ServerGateway puts the second.example line on node 1, which runs tasks.
	ServerGateway bool
	// Env sets MODE in every service.
	Env string
	// ShellImage picks another image for shell alone.
	ShellImage string
	// Dependent adds a service on shell's server that depends on shell.
	Dependent bool
	// Independent has scheduler not wait for migrate.
	Independent bool
	// SchedulerImage picks another image for scheduler alone.
	SchedulerImage string
	// ShellAt moves shell to another node than node 2.
	ShellAt int
	// Touch names one service that alone gets another environment.
	Touch string
	// Unrouted leaves out the ws.example line.
	Unrouted bool
	// ShellNodes places shell by nodes: on these servers instead of node: on
	// server 2.
	ShellNodes []int
	// Stuck names a service whose new containers never answer.
	Stuck string
	// ShellNeedsServer has shell depend on server.
	ShellNeedsServer bool
	// Crashes names the services, comma-separated, whose containers end at
	// once with status 1.
	Crashes string
	// ReplaceAll plans the deploy with --replace-all.
	ReplaceAll bool
	// Healthy has server wait for shell to be healthy; Together puts server
	// on shell's node.
	Healthy, Together bool
	// Stored has server, with Healthy, wait for scheduler and its volume to
	// be healthy too.
	Stored bool
	// Apart puts server on the third server, and has it, with Healthy, wait
	// for extra too, on node 1.
	Apart bool
	// Refused adds a line /s2 of the second host to extra, which answers 403
	// to all but /readyz; RefusedHealth is that line's health path.
	Refused       bool
	RefusedHealth string
	// GatewayOn lists the servers (indexes of prodIDs, 4: secondID) that run
	// rt-gateway; nil: 1 and 2.
	GatewayOn []int
	// GatewayOne writes rt-gateway's single server as node: instead of nodes:.
	GatewayOne bool
	// PerNode is rt-gateway's replica count on each of its servers.
	PerNode int
	// Long lets ws.example's requests run for minutes, as a stream needs.
	Long bool
	// VolumeOn is the server of scheduler and its volume; 0: 2.
	VolumeOn int
	// ShellWaits gives shell a wait_for on server, ShellWaitsFor on the
	// named service.
	ShellWaits    bool
	ShellWaitsFor string
	// ExitChecks gives shell an exit check that waits until server takes a
	// connection, and extra one that says stop.
	ExitChecks bool
	// Timeout is every line's request limit ("" the default).
	Timeout string
	// Health is the api.example line's health path ("" the default).
	Health string
	// Limits gives scheduler, which holds a volume, another memory limit: a
	// setting its running container takes.
	Limits bool
}

func imageRef(c string) string { return "docker.io/library/nginx@sha256:" + strings.Repeat(c, 64) }

func (p *prod) document(s shape) string {
	id := func(i int) string { return prodIDs[i] }
	at := func(i int) string { return "node: \"" + id(i) + "\"" }
	ids := append(slices.Clone(prodIDs), secondID)
	on := s.GatewayOn
	if on == nil {
		on = []int{1, 2}
	}
	var listed []string
	for _, i := range on {
		listed = append(listed, "\""+ids[i]+"\"")
	}
	both := "nodes: [" + strings.Join(listed, ", ") + "]"
	if s.GatewayOne {
		both = "node: " + listed[0]
	}
	if s.PerNode != 0 {
		both += ", per_node: " + strconv.Itoa(s.PerNode)
	}
	volume := 2
	if s.VolumeOn != 0 {
		volume = s.VolumeOn
	}
	svc := func(name, place, extra string, ready bool) string {
		image := s.Image
		if name == "shell" && s.ShellImage != "" {
			image = s.ShellImage
		}
		if name == "scheduler" && s.SchedulerImage != "" {
			image = s.SchedulerImage
		}
		if name == "extra" && s.SchedulerImage != "" && s.Apart {
			image = s.SchedulerImage
		}
		if name == s.Stuck {
			extra += "    environment: {STUCK: \"1\"}\n"
		}
		if slices.Contains(strings.Split(s.Crashes, ","), name) {
			extra += "    environment: {CRASH: \"1\"}\n"
		}
		if name == s.Touch {
			extra += "    environment: {TOUCHED: \"1\"}\n"
		}
		if s.Env != "" {
			extra += "    environment: {MODE: \"" + s.Env + "\"}\n"
		}
		r := ""
		if ready {
			r = ", ready: {http: /readyz, port: 8080}"
		}
		if p.secrets && name != "migrate" {
			extra += "    secrets: [{source: db, target: /run/secrets/db}]\n"
			r += ", secrets: {env: [{source: db, name: DB_PASSWORD}]}"
		}
		if name == "shell" && s.ShellWaits {
			r += ", wait_for: [{service: server}]"
		}
		if name == "shell" && s.ShellWaitsFor != "" {
			r += ", wait_for: [{service: " + s.ShellWaitsFor + ", condition: service_started}]"
		}
		if s.ExitChecks && (name == "shell" || name == "extra") {
			script := "after"
			if name == "extra" {
				script = "halt"
			}
			r += ", lifecycle: {checks: [{id: after, phase: exit, script: " + script + ", actions: {ready: restart, wait: retry, stop: keep}, interval: 5s, timeout: 3s}]}"
		}
		memory := "16m"
		if name == "scheduler" && s.Limits {
			memory = "32m"
		}
		return "  " + name + ":\n    image: " + imageRef(image) + "\n    cpus: 0.1\n    mem_limit: " + memory + "\n    networks: {app: {}}\n    x-sfc: {" + place + r + "}\n" + extra
	}
	dep := "    depends_on: {migrate: {condition: service_completed_successfully}}\n"
	server, gateway := "server", "rt-gateway"
	if s.Moved {
		server, gateway = "server-m", "rt-gateway-m"
	}
	shellPlace := at(cmp.Or(s.ShellAt, 2))
	if s.ShellNodes != nil {
		var on []string
		for _, i := range s.ShellNodes {
			on = append(on, "\""+ids[i]+"\"")
		}
		shellPlace = "nodes: [" + strings.Join(on, ", ") + "]"
	}
	d := "name: web\nx-sfc:\n"
	if s.ExitChecks {
		d += `  lifecycle:
    scripts:
      after:
        source: |
          export default async function check(req, probe) {
            try {
              const r = await probe.connect({ service: "server", port: 8080 });
              if (r.connected) return { status: "pass", reason: "ready" };
            } catch (e) {}
            return { status: "fail", reason: "wait" };
          }
      halt:
        source: |
          export default async function check() { return { status: "fail", reason: "stop" }; }
`
	}
	d += "  ingress:\n"
	routes := [][2]string{{prodHosts[0], server}, {prodHosts[1], "shell"}, {prodHosts[2], gateway}}
	if s.Unrouted {
		routes = routes[:2]
	}
	if s.NoFirst {
		routes = nil
	}
	for _, l := range routes {
		health := "/readyz"
		if l[0] == prodHosts[0] && s.Health != "" {
			health = s.Health
		}
		d += "  - node: \"" + p.gateway + "\"\n    host: " + l[0] + "\n    service: " + l[1] + "\n    port: 8080\n    health: " + health + "\n"
		if s.Long && l[0] == prodHosts[2] {
			d += "    limits: {timeout: 10m, idle: 5m}\n"
		} else if s.Timeout != "" {
			d += "    limits: {timeout: " + s.Timeout + "}\n"
		}
	}
	if s.ServerGateway {
		d += "  - node: \"" + id(1) + "\"\n    host: " + secondHost + "\n    service: shell\n    port: 8080\n    health: /readyz\n"
	}
	if s.Second {
		d += "  - node: \"" + secondID + "\"\n    host: " + secondHost + "\n    service: " + cmp.Or(s.SecondService, "shell") + "\n    port: 8080\n    health: /readyz\n"
	}
	if s.Refused {
		d += "  - node: \"" + id(3) + "\"\n    host: " + prodHosts[1] + "\n    path: /s2\n    service: extra\n    port: 8080\n"
		if s.RefusedHealth != "" {
			d += "    health: " + s.RefusedHealth + "\n"
		}
	}
	shellDep := ""
	if s.ShellNeedsServer {
		shellDep = "    depends_on: [server]\n"
	}
	d += "services:\n" + svc("migrate", at(1), "", false) + svc("shell", shellPlace, shellDep, true)
	serverDep, serverOn := dep, 1
	if s.Healthy {
		serverDep = "    depends_on: {shell: {condition: service_healthy}}\n"
		if s.Stored {
			serverDep = "    depends_on: {shell: {condition: service_healthy}, scheduler: {condition: service_healthy}}\n"
		}
		if s.Apart {
			serverDep = "    depends_on: {shell: {condition: service_healthy}, extra: {condition: service_healthy}}\n"
		}
	}
	if s.Together {
		serverOn = 2
	}
	serverAt := at(serverOn)
	if s.Apart {
		serverAt = "node: \"" + secondID + "\""
	}
	d += svc(server, serverAt, serverDep, true) + svc(gateway, both, "", true)
	vol := "    volumes: [{type: volume, source: data, target: /data}]\n"
	if without("volume") {
		vol = ""
	}
	after := dep
	if s.Independent {
		after = ""
	}
	d += svc("scheduler", at(volume), vol+after, true)
	if s.Dependent {
		d += svc("follower", at(2), "    depends_on: [shell]\n", true)
	}
	if s.Extra {
		extraOn := 2
		if s.Apart {
			extraOn = 1
		}
		d += svc("extra", at(extraOn), "", true)
	}
	d += "networks:\n  app: {external: true, name: lan}\n"
	if p.secrets {
		d += "secrets:\n  db: {external: true, name: data, x-sfc: {key: DB_PASSWORD}}\n"
	}
	if without("volume") {
		return d
	}
	return d + "volumes:\n  data:\n    x-sfc: {" + at(volume) + ", uid: 10001, gid: 10001, mode: \"0750\"}\n"
}

// newProd starts the cluster and sets up tenant shop, its network, the
// domains and the gateway.
func newProd(t *testing.T, ctx context.Context, more ...Option) *prod {
	t.Helper()
	return newProdServers(t, ctx, false, more...)
}

// newProdServers with third makes the second gateway-only node a task server
// of the app too.
func newProdServers(t *testing.T, ctx context.Context, third bool, more ...Option) *prod {
	t.Helper()
	// In a deploy fault run every service but migrate reads a Vault secret, so
	// each fault is tried on an app that has private inputs.
	secrets := os.Getenv("SFC_DEPLOY_FAULTS") != ""
	opts := []Option{Gateway(prodIDs[3])}
	if secrets {
		opts = append(opts, withVault(t))
	}
	opts = append(opts, more...)
	if os.Getenv("SFC_DEPLOY_DEBUG") != "" {
		opts = append(opts, func(n *Node) {
			n.Config.Diagnostics = config.Diagnostics{Enabled: true, Debug: []string{"all"}}
		})
	}
	ids := prodIDs
	if len(more) != 0 || third {
		ids = append(slices.Clone(prodIDs), secondID)
	}
	c := NewIsolatedIDs(t, ctx, ids, opts...)
	p := &prod{gateway: prodIDs[3], secrets: secrets, ctx: ctx, t: t, c: c, serving: map[string]func(){}, bad: map[string]int{}, hits: map[string]int{}}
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
	if third {
		members = append(members, secondID)
	}
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, members))
	for _, scope := range []string{"", "shop"} {
		for _, n := range members {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20, MaxIngressInstances: 8, MaxIngressListeners: 16, MaxIngressRequests: 1024, MaxIngressConnections: 1024, IngressBufferBytes: 64 << 20})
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
		for _, image := range []string{"a", "b", "c", "d"} {
			n.Engine.Publish(cfg, imageRef(image))
		}
	}
	p.behave()
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(10 * time.Second)
	if p.secrets {
		p.secret()
		c.approve = p.approve
	}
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
				for _, name := range []string{"migrate", "shell", "server", "server-m", "rt-gateway", "rt-gateway-m", "scheduler", "extra", "follower"} {
					base := "workload/task/shop/web/" + name
					for _, key := range []string{base, base + "/" + n.ID + "/r1", base + "/" + n.ID + "/r2"} {
						for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": key}) {
							// A container that stopped lost its listener: served
							// again when it starts again.
							if stop := p.serving[id]; stop != nil && !slices.Contains(running, id) {
								stop()
								delete(p.serving, id)
							}
							if p.serving[id] != nil && (name == "migrate" || !p.restarts.Load()) || !slices.Contains(running, id) || slices.Contains(n.Engine.Env(id), "STUCK=1") {
								continue
							}
							crashes := slices.Contains(n.Engine.Env(id), "CRASH=1")
							if name == "migrate" || crashes {
								status := 0
								if crashes {
									status = 1
								}
								if n.Engine.Exit(id, status) == nil {
									p.serving[id] = func() {}
								}
								continue
							}
							if stop, err := n.Engine.Serve(id, ":8080", p.answer(ni, name, strings.TrimPrefix(key, "workload/task/shop/web/"))); err == nil {
								p.serving[id] = stop
							}
						}
					}
				}
			}
		}
	}()
}

func (p *prod) get(host string) (int, string) { return getFrom(p.host, host) }

// getFrom asks the gateway at address for host.
func getFrom(address, host string) (int, string) {
	req, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
	req.Host = host
	// Longer than the gateway holds a request for a restarting server (10 s).
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 200))
	return res.StatusCode, string(raw)
}

// slowAnswer is how long an answer may take from a host whose server is not
// away.
const slowAnswer = 3 * time.Second

// watch asks every host, each on its own, until the returned function is
// called, counting the answers that are not 200 or come late.
func (p *prod) watch() (stop func()) {
	done := make(chan struct{})
	var over sync.WaitGroup
	for _, h := range prodHosts {
		over.Add(1)
		go func() {
			defer over.Done()
			down := false
			for {
				asked := time.Now()
				code, body := p.get(h)
				took := time.Since(asked)
				excused := p.excused(h, code, time.Now())
				p.mu.Lock()
				switch {
				case code != 200 && !excused:
					p.bad[fmt.Sprintf("during %s: %s %d %.60s", p.step, h, code, body)]++
				case code == 200 && took > slowAnswer && p.outages[h] == nil:
					p.bad[fmt.Sprintf("during %s: %s answered later than %s", p.step, h, slowAnswer)]++
				}
				p.mu.Unlock()
				if down != (code != 200) {
					down = code != 200
					p.t.Logf("GAP %s %s %d %.40s containers %s", time.Now().Format("15:04:05.000"), h, code, body, p.containers(h))
				}
				select {
				case <-done:
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}()
	}
	return func() { close(done); over.Wait() }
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
	// upload plans the file against the state of now and uploads the plan.
	upload := func(name string) (parts int) {
		doc := p.document
		if p.doc != nil {
			doc = p.doc
		}
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc(s)), Deployment: "prod", CheckerSources: p.sources, ReplaceAll: s.ReplaceAll})
		p.artifact = artifact
		c.Change(0, name+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: name, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for ; parts*deployment.ArtifactPartBytes < len(artifact); parts++ {
			end := min(len(artifact), (parts+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%03d", name, parts), "put-app-part", uint64(parts+1), control.AppUploadPart{Tenant: "shop", ID: name, Index: parts, Data: artifact[parts*deployment.ArtifactPartBytes : end]})
		}
		return parts
	}
	name := id
	parts := upload(name)
	begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
	// A refused request takes one of the login's 256 places, so a refusal is
	// followed by a wait for the app to move before the next one.
	var refused state.Result
	var err error
	for try, end := 0, time.Now().Add(3*time.Minute); ; try++ {
		apps, aerr := c.Policy.Apps(c.State())
		if aerr != nil {
			t.Fatal(aerr)
		}
		revision, found := uint64(0), false
		for _, r := range apps.Records() {
			if r.App == "web" {
				revision, begin.Target, found = r.Revision, r.BeginTarget, true
			}
		}
		if !found {
			target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
			begin.Target = &target
		}
		var result state.Result
		result, err = c.TryResult(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", revision, begin)
		if err == nil && result.Code == state.Applied {
			return p.settle(id, limit)
		}
		if err == nil {
			refused = result
		}
		if p.refuseAfter > 0 && try+1 >= p.refuseAfter || time.Now().After(end) {
			break
		}
		for moved := time.Now().Add(10 * time.Second); time.Now().Before(moved); time.Sleep(500 * time.Millisecond) {
			now, aerr := c.Policy.Apps(c.State())
			if aerr != nil {
				t.Fatal(aerr)
			}
			if slices.ContainsFunc(now.Records(), func(r control.AppView) bool { return r.App == "web" && r.Revision != revision }) {
				break
			}
		}
		// Plan against the state of now, as a person does by running deploy
		// again.
		c.Try(0, name+"-abort", "abort-app-upload", uint64(parts+1), control.AppUploadSelection{Tenant: "shop", ID: name})
		name = fmt.Sprintf("%s-r%d", id, try)
		parts = upload(name)
		begin.Upload = name
	}
	return fmt.Sprintf("%s not accepted: code=%v reason=%q err=%v", id, refused.Code, refused.Reason, err)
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
			if r.App == "web" {
				status = r.Operation.ID + " " + r.Operation.Status
			}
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
		if got := p.deploy(id, s, deployLimit); got != id+" Succeeded" {
			p.report()
			t.Fatal(id, ": ", got)
		}
		t.Logf("TIME %s %s", id, time.Since(started).Round(100*time.Millisecond))
		p.answersAll(id)
	}
	step("first", shape{Image: "a"})
	stop := p.watch()
	// scheduler holds a volume, so its new container starts only after the
	// old one is gone: this is the time it is not running. It holds the 10 s
	// DNS TTL of the old address, and must not add the managed step's drift
	// to it (26 s without the wake at the hold's end).
	var gone time.Time
	var down time.Duration
	p.tick = func() {
		switch running := p.running("scheduler"); {
		case !running && gone.IsZero():
			gone = time.Now()
		case running && !gone.IsZero():
			down, gone = time.Since(gone), time.Time{}
		}
	}
	step("images", shape{Image: "b"})
	p.tick = nil
	t.Logf("TIME stop-first scheduler not running %s", down.Round(100*time.Millisecond))
	if down == 0 || down > 22*time.Second {
		t.Errorf("scheduler was not running for %s", down)
	}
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

// running reports whether a container of service runs on any node.
func (p *prod) running(service string) bool {
	for _, n := range p.c.Nodes {
		if n.Engine == nil {
			continue
		}
		running := n.Engine.Running()
		for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service}) {
			if slices.Contains(running, id) {
				return true
			}
		}
	}
	return false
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
			for _, k := range []string{key, key + "/" + n.ID + "/r1", key + "/" + n.ID + "/r2"} {
				for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": k}) {
					out += fmt.Sprintf("[node%d %s %.8s running=%t]", ni, base, id, slices.Contains(running, id))
				}
			}
		}
	}
	return out
}

// answer is one container's program: /sse streams until it is closed.
func (p *prod) answer(node int, name, replica string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		sick := p.sick == node
		if r.URL.Path == "/" {
			p.hits[replica]++
		}
		p.mu.Unlock()
		if sick {
			http.Error(w, "sick", http.StatusServiceUnavailable)
			return
		}
		if name == "extra" && r.URL.Path != "/readyz" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// ?hold=30s ends the answer after that long, for requests a test
		// keeps open; the header goes at once.
		if hold, err := time.ParseDuration(r.URL.Query().Get("hold")); err == nil {
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(hold):
			}
		}
		if r.URL.Path == "/events" {
			serveName(name)(w, r)
			return
		}
		if r.URL.Path != "/sse" {
			_, _ = w.Write([]byte(name))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			if _, err := fmt.Fprintf(w, "data: %d\n\n", node); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
}

// serveName answers with the service's name, and on /events with an event
// stream that says it again and again.
func serveName(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// ?hold=30s ends the answer after that long, for requests a test
		// keeps open; the header goes at once.
		if hold, err := time.ParseDuration(r.URL.Query().Get("hold")); err == nil {
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(hold):
			}
		}
		if r.URL.Path != "/events" {
			_, _ = w.Write([]byte(name))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for r.Context().Err() == nil {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", name); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
		}
	}
}
