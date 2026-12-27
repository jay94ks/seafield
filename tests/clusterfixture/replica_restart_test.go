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

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/vishvananda/netns"
)

// A service with a replica on each of two servers answers every request while
// sfcd on one of them is killed, and again while it restarts, and the restarted
// server's replica serves again.
func TestRequestsSurviveReplicaServerRestart(t *testing.T) {
	restartReplica(t, [2]int{0, 1}, 2, 1)
}

// restartReplica runs replicas on the two servers of replicas, the gateway on
// gatewayAt and restarts sfcd on victim.
func restartReplica(t *testing.T, replicas [2]int, gatewayAt, victim int) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	two := []string{ids[replicas[0]], ids[replicas[1]]}
	gateway := ids[gatewayAt]
	c := NewIsolatedIDs(t, ctx, ids, Gateway(gateway))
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
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20, MaxIngressInstances: 8, MaxIngressListeners: 8, MaxIngressRequests: 2048, MaxIngressConnections: 4096, IngressBufferBytes: 64 << 20})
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
	doc := "name: web\nx-sfc:\n  ingress:\n  - node: \"" + gateway + "\"\n    host: " + host + "\n    service: server\n    port: 8080\n    health: /readyz\n" +
		"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {nodes: [\"" + two[0] + "\", \"" + two[1] + "\"], ready: {http: /readyz, port: 8080}}\n" +
		"networks:\n  app: {external: true, name: lan}\n"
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
	deploy := func(id string) {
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
	c.Wait("the feature on", func() bool { return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppReplicaServerIDV1) })
	deploy("first")

	served := map[string]bool{}
	var mu sync.Mutex
	get := func(method string) (string, error) {
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader("hello")
		}
		request, _ := http.NewRequest(method, "http://"+address+"/", body)
		request.Host = host
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Do(request)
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
	c.Wait("both replicas answer through the gateway", func() bool {
		for _, i := range replicas {
			id := ids[i]
			for _, container := range c.Nodes[i].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/server/" + id + "/r1"}) {
				if served[container] {
					continue
				}
				if stop, err := c.Nodes[i].Engine.Serve(container, ":8080", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, id) })); err == nil {
					served[container] = true
					t.Cleanup(stop)
				}
			}
		}
		if body, err := get(http.MethodGet); err == nil {
			served[body] = true
		}
		return served[ids[replicas[0]]] && served[ids[replicas[1]]]
	})
	c.Wait("the deploy is over", func() bool { _, s := app(); return s == "first Succeeded" })

	// A GET and a POST every 100 ms, each on its own connection.
	var sent, slow int
	var longest time.Duration
	var failed []string
	back := 0
	since := time.Now()
	stop := make(chan struct{})
	var load sync.WaitGroup
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		load.Add(1)
		go func() {
			defer load.Done()
			for {
				select {
				case <-stop:
					return
				case <-time.After(100 * time.Millisecond):
				}
				load.Add(1)
				go func() {
					defer load.Done()
					begun := time.Now()
					body, err := get(method)
					took := time.Since(begun)
					mu.Lock()
					defer mu.Unlock()
					sent++
					longest = max(longest, took)
					if took > 2*time.Second {
						slow++
					}
					if took > 1500*time.Millisecond {
						t.Logf("slow: %s sent %.1fs took %.2fs", method, begun.Sub(since).Seconds(), took.Seconds())
					}
					if err != nil {
						failed = append(failed, fmt.Sprintf("%.1fs %s: %v", begun.Sub(since).Seconds(), method, err))
					} else if body == ids[victim] {
						back++
					}
				}()
			}
		}()
	}
	answersAgain := func(what string) {
		started := time.Now()
		mu.Lock()
		before := back
		mu.Unlock()
		c.Wait("the restarted server's replica answers after "+what, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return back > before+20
		})
		t.Logf("%s: the restarted replica answers again at %.1fs", what, time.Since(since).Seconds())
		if took := time.Since(started); took > time.Minute {
			t.Errorf("after %s the restarted replica took %s to answer again", what, took.Round(time.Second))
		}
	}
	n := c.Nodes[victim]
	time.Sleep(3 * time.Second)

	// Killed: nobody is told. The namespace with its containers stays.
	kept, err := netns.GetFromPid(n.child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("kill at %.1fs", time.Since(since).Seconds())
	_ = n.child.Process.Kill()
	_ = n.child.Wait()
	_ = n.stdin.Close()
	n.child, n.stdin, n.kept = nil, nil, kept
	time.Sleep(5 * time.Second)
	if err = c.runChild(n, victim, childSpec{Reopen: true}); err != nil {
		t.Fatal(err)
	}
	t.Logf("started at %.1fs", time.Since(since).Seconds())
	answersAgain("a kill")

	t.Logf("restart at %.1fs", time.Since(since).Seconds())
	if err = c.RestartDaemon(victim); err != nil {
		t.Fatal(err)
	}
	t.Logf("started at %.1fs", time.Since(since).Seconds())
	answersAgain("a restart")

	close(stop)
	load.Wait()
	t.Logf("%d requests, %d over 2s, longest %.2fs", sent, slow, longest.Seconds())
	if len(failed) != 0 {
		t.Fatalf("%d of %d requests failed, the first: %v", len(failed), sent, failed[:min(len(failed), 10)])
	}
}
