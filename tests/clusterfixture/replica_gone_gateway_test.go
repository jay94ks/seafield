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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// A deploy that names a server less for a service removes the container there
// once the others serve, and every request through the gateway is answered.
func TestGatewayKeepsServingWhileAServerLeavesAService(t *testing.T) {
	moveReplicas(t, []int{0, 1}, []int{0}, nil)
}

// The same when the service moves to another server.
func TestGatewayKeepsServingWhileAServiceMovesServers(t *testing.T) {
	moveReplicas(t, []int{0}, []int{1}, nil)
}

// Both where the listener's step arrives only after the second wave surges, so
// the listener that waits still sends to the replica that leaves.
func TestGatewayFinishesAServerLeavingWhoseListenerStepIsLate(t *testing.T) {
	lateReplicas(t, []int{0, 1}, []int{0})
}

// A move to another server has one wave, so the step is delayed by time.
func TestGatewayFinishesAServiceMoveWhoseListenerStepIsLate(t *testing.T) {
	late(t, moveReplicas(t, []int{0}, []int{1}, func(id string) Option { return ListenerStepDelayed(id, 20*time.Second) }))
}

func lateReplicas(t *testing.T, from, to []int) {
	late(t, moveReplicas(t, from, to, ListenerStepAfterSurge))
}

func late(t *testing.T, c *Cluster) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(filepath.Dir(c.Nodes[2].Socket), listenerHeld)); err != nil {
		t.Error("the listener step was never held, so the order was not forced:", err)
	}
}

// moveReplicas deploys a service on the servers from, then a new version on
// the servers to, with the gateway on a third server.
func moveReplicas(t *testing.T, from, to []int, late func(string) Option) *Cluster {
	t.Helper()
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	more := func(gateway string) []Option {
		if late == nil {
			return nil
		}
		return []Option{late(gateway)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	two := []string{ids[0], ids[1]}
	gatewayAt := 2
	gateway := ids[gatewayAt]
	c := NewIsolatedIDs(t, ctx, ids, append([]Option{Gateway(gateway)}, more(gateway)...)...)
	address, _, _ := net.SplitHostPort(c.Nodes[gatewayAt].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(address)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: address + ":80"}}}
	c.Change(0, "gateways", "set-node-gateways", 0, control.NodeGatewaysChange{Node: gateway, External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	const host = "api.example"
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: host, Value: raw}}})
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, two))
	for _, scope := range []string{"", "shop"} {
		for _, n := range two {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 32, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20, MaxIngressInstances: 8, MaxIngressListeners: 8, MaxIngressRequests: 2048, MaxIngressConnections: 4096, IngressBufferBytes: 64 << 20})
		}
	}
	var lan []tenancy.TUNNode
	for i, n := range two {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
	c.Change(0, "dns", "configure-network-dns", c.State().Object(services.ManagedDNSKey("shop", "lan")).Revision, services.ManagedDNSDefinition{Schema: 1, Tenant: "shop", Network: "lan", Policy: services.ManagedDNSPolicy{Enabled: true, Upstreams: []netip.AddrPort{}, Zone: "lan.sfc.test.", TTL: 10, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, MaxQueries: 64, MaxCacheEntries: 64, MaxResponseBytes: 4096, MaxConnections: 16, RequestTimeoutMS: 5000}})
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	for _, n := range c.Nodes {
		n.Engine.Publish(cfg, image)
	}
	doc := func(mode string, nodes []int) string {
		list := []string{}
		for _, i := range nodes {
			list = append(list, "\""+ids[i]+"\"")
		}
		return "name: web\nx-sfc:\n  ingress:\n  - node: \"" + gateway + "\"\n    host: " + host + "\n    service: server\n    port: 8080\n    health: /readyz\n" +
			"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + mode + "}\n    networks: {app: {}}\n    x-sfc: {nodes: [" + strings.Join(list, ", ") + "], ready: {http: /readyz, port: 8080}}\n" +
			"networks:\n  app: {external: true, name: lan}\n"
	}
	app := func() (revision uint64, status string) {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range apps.Records() {
			return r.Revision, r.Operation.ID + " " + r.Operation.Status
		}
		return 0, ""
	}
	deploy := func(id, doc string) {
		t.Helper()
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
		revision, _ := app()
		if revision == 0 {
			target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
			begin.Target = &target
		}
		c.Change(0, id, "begin-app", revision, begin)
	}

	c.Wait("app facts on", func() bool { return control.AppFactsActive(c.State()) })
	c.Wait("the feature on", func() bool {
		return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppReplicaGoneV1) && c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppIngressReplicaSetV1)
	})
	containers := func(i int) []string {
		return c.Nodes[i].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/server/" + ids[i] + "/r1"})
	}
	get := func() (string, error) {
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
		request.Host = host
		response, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(request)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if response.StatusCode != http.StatusOK {
			return "", fmt.Errorf("%d %s", response.StatusCode, strings.TrimSpace(string(raw)))
		}
		return string(raw), err
	}
	// Every container answers with its own name as soon as it runs.
	done := make(chan struct{})
	var loops sync.WaitGroup
	served := map[string]func(){}
	defer func() {
		close(done)
		loops.Wait()
		for _, stop := range served {
			stop()
		}
	}()
	loops.Add(1)
	go func() {
		defer loops.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			for _, i := range []int{0, 1} {
				running := c.Nodes[i].Engine.Running()
				for _, container := range containers(i) {
					if served[container] != nil || !slices.Contains(running, container) {
						continue
					}
					name := fmt.Sprintf("%d %s", i, container)
					if stop, err := c.Nodes[i].Engine.Serve(container, ":8080", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, name) })); err == nil {
						served[container] = stop
					}
				}
			}
		}
	}()
	settled := func(id string) {
		c.Wait("deploy "+id+" succeeded", func() bool { _, s := app(); return s == id+" Succeeded" })
	}
	deploy("first", doc("one", from))
	settled("first")
	c.Wait("the gateway serves", func() bool { _, err := get(); return err == nil })
	old := map[string]bool{}
	for _, i := range from {
		for _, container := range containers(i) {
			old[fmt.Sprintf("%d %s", i, container)] = true
		}
	}

	var mu sync.Mutex
	var sent int
	var failed []string
	stop := make(chan struct{})
	var load sync.WaitGroup
	load.Add(1)
	go func() {
		defer load.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			_, err := get()
			mu.Lock()
			sent++
			if err != nil {
				failed = append(failed, time.Now().Format("15:04:05.000")+" "+err.Error())
			}
			mu.Unlock()
		}
	}()
	deploy("two", doc("two", to))
	settled("two")
	time.Sleep(3 * time.Second)
	close(stop)
	load.Wait()
	t.Logf("%d requests, %d failed", sent, len(failed))
	if len(failed) != 0 {
		t.Errorf("%d of %d requests failed, the first: %v", len(failed), sent, failed[:min(len(failed), 10)])
	}
	for _, i := range []int{0, 1} {
		want := 0
		if slices.Contains(to, i) {
			want = 1
		}
		if got := containers(i); len(got) != want {
			t.Errorf("server %d holds %d containers of the service, want %d", i, len(got), want)
		}
	}
	for range 40 {
		answer, err := get()
		if err != nil || old[answer] {
			t.Errorf("after the deploy the gateway answered %q, %v", answer, err)
			break
		}
	}
	return c
}
