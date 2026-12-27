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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// A deploy with prune removes a service that left the file. Requests to
// the routed service that stays are all answered
// through the gateway, and the removed one's volume keeps its data.
func TestGatewayKeepsServingWhileADeployRemovesAService(t *testing.T) {
	removeWhileServing(t, false, false, false, false)
}

// The same when a service with a volume changes too, so that the server's
// wave splits: the removal still comes last.
func TestGatewayKeepsServingWhileASplitDeployRemovesAService(t *testing.T) {
	removeWhileServing(t, true, false, false, false)
}

// The removed service needs the routed one, and the same deploy replaces the
// routed one: the removed service stops first and the routed one is replaced
// beside its original, so every request is still answered.
func TestGatewayKeepsServingWhileADeployRemovesADependent(t *testing.T) {
	removeWhileServing(t, false, true, false, false)
}

// The same removal where the routed service's new container never answers: a
// corrected file that has the removed service again takes the deploy over, and
// every request to the routed service is answered all along.
func TestGatewayKeepsServingThroughATakeoverAfterAPrune(t *testing.T) {
	removeWhileServing(t, false, true, true, false)
}

// The removed service has its own line on the listener the routed one uses:
// the listener drains it for the removal, so the request it still serves is
// answered and the routed service is answered all along.
func TestGatewayFinishesARequestOnARemovedServiceLine(t *testing.T) {
	removeWhileServing(t, false, true, false, true)
}

// The same line removal where the listener's step without the removed line
// arrives only after the wave that replaces the routed service surges: the
// listener that waits still lists the removed service, which has no container.
func TestGatewayFinishesARemovedServiceLineWhoseListenerStepIsLate(t *testing.T) {
	c := removeWhileServing(t, false, true, false, true, ListenerStepAfterSurge("node-1"))
	if _, err := os.Stat(filepath.Join(filepath.Dir(c.Nodes[1].Socket), listenerHeld)); err != nil {
		t.Fatal("the listener step was never held, so the order was not forced:", err)
	}
}

// The same line removal where the removed service does not need the routed
// one.
func TestGatewayFinishesARequestOnARemovedLineWithoutADependent(t *testing.T) {
	removeWhileServing(t, false, false, false, true)
}

func removeWhileServing(t *testing.T, split, dependent, takeover, routed bool, more ...Option) *Cluster {
	t.Helper()
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := NewIsolated(t, ctx, 2, append([]Option{Gateway("node-1")}, more...)...)
	address, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(address)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: address + ":80"}}}
	c.Change(0, "gateways", "set-node-gateways", 0, control.NodeGatewaysChange{Node: "node-1", External: &external})
	hosts := []string{"api.example"}
	for _, d := range hosts {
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
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{"node-0"}))
	for _, scope := range []string{"", "shop"} {
		c.Change(0, "quota-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: "node-0", Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 16, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
	}
	resources, _ := c.Policy.Resources(c.State())
	lan := tenancy.TUNNode{Node: "node-0", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.199.1.0/24"), Gateway: netip.MustParseAddr("10.199.1.1"), MTU: 1280}}}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: []tenancy.TUNNode{lan}})
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[0].Engine.Publish(cfg, image)

	service := func(name, mode, more string) string {
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + mode + "}\n    networks: {app: {}}\n" + more + "    x-sfc: {node: node-0, ready: {http: /readyz, port: 8080}}\n"
	}
	doc := func(mode string, old bool) string {
		route := func(i int, service string) string {
			return "  - node: node-1\n    host: " + hosts[i] + "\n    service: " + service + "\n    port: 8080\n    health: /readyz\n"
		}
		routes, services, volumes := route(0, "server"), service("server", mode, ""), ""
		if split {
			services += service("db", mode, "    volumes: [{type: volume, source: dbdata, target: /data}]\n")
			volumes = "volumes:\n  dbdata:\n    x-sfc: {node: node-0, uid: 10001, gid: 10001, mode: \"0750\"}\n"
		}
		if old && routed {
			routes += route(0, "legacy") + "    path: /legacy\n"
		}
		if old {
			more := "    volumes: [{type: volume, source: data, target: /data}]\n"
			if dependent {
				more += "    depends_on: {server: {condition: service_started}}\n"
			}
			services += service("legacy", "one", more)
			if volumes == "" {
				volumes = "volumes:\n"
			}
			volumes += "  data:\n    x-sfc: {node: node-0, uid: 10001, gid: 10001, mode: \"0750\"}\n"
		}
		return "name: web\nx-sfc:\n  ingress:\n" + routes + "services:\n" + services + "networks:\n  app: {external: true, name: lan}\n" + volumes
	}
	deploy := func(id, doc string, prune bool) {
		t.Helper()
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod", Prune: prune})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id, Prune: prune}
		try := 0
		c.Wait("deploy "+id+" accepted", func() bool {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			expected := uint64(0)
			if records := apps.Records(); len(records) == 1 {
				expected, begin.Target = records[0].Revision, records[0].BeginTarget
			} else {
				target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
				begin.Target = &target
			}
			try++
			code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
			return err == nil && code == state.Applied
		})
	}
	containers := func(service string) []string {
		return c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service})
	}
	var mu sync.Mutex
	// While hold is set, a container of the routed service that is not in
	// answering does not answer: it stands for a new one that never gets
	// ready.
	hold, answering := false, map[string]bool{}
	served := map[string]func(){}
	var failed []string
	total, watching := 0, false
	done := make(chan struct{})
	var loops sync.WaitGroup
	defer func() {
		close(done)
		loops.Wait()
		for _, stop := range served {
			stop()
		}
	}()
	slow := make(chan struct{}, 1)
	// Every container answers as soon as it runs.
	loops.Add(2)
	go func() {
		defer loops.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			running := map[string]bool{}
			for _, ref := range c.Nodes[0].Engine.Running() {
				running[ref] = true
			}
			for _, service := range []string{"server", "db", "legacy"} {
				for _, ref := range containers(service) {
					mu.Lock()
					silent := hold && service == "server" && !answering[ref]
					mu.Unlock()
					if served[ref] != nil || !running[ref] || silent {
						continue
					}
					stop, err := c.Nodes[0].Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if strings.HasSuffix(r.URL.Path, "/slow") {
							slow <- struct{}{}
							time.Sleep(8 * time.Second)
						}
						_, _ = w.Write([]byte("ok"))
					}))
					if err == nil {
						served[ref] = stop
					}
				}
			}
		}
	}()
	request := func(host string) (int, error) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
		req.Host = host
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return 0, err
		}
		_, err = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		return res.StatusCode, err
	}
	go func() {
		defer loops.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			mu.Lock()
			on := watching
			mu.Unlock()
			if !on {
				continue
			}
			code, err := request(hosts[0])
			mu.Lock()
			total++
			if err != nil || code != http.StatusOK {
				failed = append(failed, fmt.Sprintf("%s %d %v", time.Now().Format("15:04:05.000"), code, err))
			}
			mu.Unlock()
		}
	}()
	settled := func(id string, legacy int) {
		tick := time.Now()
		c.Wait("deploy "+id+" succeeded", func() bool {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			execution, ok := apps.Execution("shop", "web")
			if ok && time.Since(tick) > 40*time.Second {
				tick = time.Now()
				t.Log(id, execution.ActiveOperation(), execution.Status(), containers("server"), containers("legacy"), c.Nodes[0].Engine.Running())
				for _, r := range apps.Records() {
					raw, _ := json.Marshal(r)
					t.Log(string(raw))
				}
			}
			return ok && execution.ActiveOperation() == id && execution.Status() == "Succeeded" && len(containers("server")) == 1 && len(containers("legacy")) == legacy
		})
	}

	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	deploy("one", doc("one", true), false)
	settled("one", 1)
	c.Wait("the gateway serves", func() bool {
		code, err := request(hosts[0])
		return err == nil && code == http.StatusOK
	})
	mounts := c.Nodes[0].Engine.Mountpoints(nil)
	var kept []string
	for name, path := range mounts {
		if err := os.WriteFile(filepath.Join(path, "keep"), []byte("data"), 0o600); err != nil {
			t.Fatal(name, err)
		}
		kept = append(kept, path)
	}
	if len(kept) == 0 {
		t.Fatal("no volume to keep")
	}
	before, second := containers("server")[0], "one"
	if split {
		second = "two"
	}
	mu.Lock()
	watching = true
	mu.Unlock()
	next := second
	if dependent {
		next = "two"
	}
	if takeover {
		mu.Lock()
		hold, answering[before] = true, true
		mu.Unlock()
	}
	finished := make(chan string, 1)
	if routed {
		go func() {
			req, _ := http.NewRequest(http.MethodGet, "http://"+address+"/legacy/slow", nil)
			req.Host = hosts[0]
			res, err := (&http.Client{Timeout: time.Minute}).Do(req)
			if err != nil {
				finished <- err.Error()
				return
			}
			body, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			finished <- fmt.Sprint(res.StatusCode, " ", string(body), " ", err)
		}()
		select {
		case <-slow:
		case got := <-finished:
			t.Fatal("the removed service's line did not take the request:", got)
		}
	}
	deploy("two", doc(next, false), true)
	if split {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		if r := apps.Records()[0].Replacement; r == nil || r.Waves != 3 {
			t.Fatalf("want a surge wave, a stop-first wave and the removal: %+v", r)
		}
	}
	if takeover {
		c.Wait("the removed service stopped and the new container runs beside", func() bool {
			return len(containers("legacy")) == 0 && len(containers("server")) == 2
		})
		var stuck string
		for _, ref := range containers("server") {
			if ref != before {
				stuck = ref
			}
		}
		time.Sleep(3 * time.Second)
		deploy("three", doc("three", true), true)
		c.Wait("the corrected container replaces the stuck one", func() bool {
			found := false
			for _, ref := range containers("server") {
				if ref != before && ref != stuck {
					mu.Lock()
					answering[ref], found = true, true
					mu.Unlock()
				}
			}
			return found
		})
		settled("three", 1)
	} else {
		settled("two", 0)
	}
	if replaced := containers("server")[0] != before; !split && replaced != dependent {
		t.Fatal("the routed service was replaced:", replaced)
	}
	time.Sleep(3 * time.Second)
	for _, path := range kept {
		if raw, err := os.ReadFile(filepath.Join(path, "keep")); err != nil || string(raw) != "data" {
			t.Fatal("the removed service's volume lost its data", path, err)
		}
	}
	if routed {
		if got := <-finished; got != "200 ok <nil>" {
			t.Fatal("the request on the removed service:", got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(failed) != 0 {
		t.Fatalf("%d of %d requests failed: %v", len(failed), total, failed[:min(len(failed), 10)])
	}
	t.Log(total, "requests answered")
	return c
}
