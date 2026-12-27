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
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// A service placed on several servers (x-sfc.nodes) in a network with managed
// DNS, on servers with real ids: 16 hex digits that start with a digit. While
// one server runs a build without buildinfo.AppReplicaServerIDV1 every server
// refuses the Tasks alike; once all have it, the same app deploys and answers
// through the gateway on both servers.
func TestReplicasRunOnServersWhoseIDStartsWithADigit(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	gateway, two := ids[2], ids[:2]
	c := NewIsolatedIDs(t, ctx, ids, Gateway(gateway), Without(gateway, buildinfo.AppReplicaServerIDV1.String()))
	address, _, _ := net.SplitHostPort(c.Nodes[2].Config.Node.Listen)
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
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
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
		"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {nodes: [\"" + ids[0] + "\", \"" + ids[1] + "\"], ready: {http: /readyz, port: 8080}}\n" +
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
	deploy("mixed")
	c.Wait("the mixed cluster refuses the replicas", func() bool { _, s := app(); return s == "mixed Failed" })
	if used, ok := c.State().FeaturesUsed(); !ok || used.Has(buildinfo.AppReplicaServerIDV1) {
		t.Fatal("a mixed cluster recorded the feature", used)
	}
	// The failed deploy's last reports still move the revision.
	tries := 0
	c.Wait("down accepted", func() bool {
		tries++
		revision, _ := app()
		code, err := c.Try(0, fmt.Sprintf("down-%d", tries), "down-app", revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down"})
		if err != nil {
			t.Fatal("down", err)
		}
		return code == state.Applied
	})
	c.Wait("the failed app is down", func() bool { _, s := app(); return s == "" || strings.HasSuffix(s, " Retired") })

	if err := c.Restart(2); err != nil {
		t.Fatal("upgrade the gateway", err)
	}
	c.Wait("the feature on", func() bool {
		return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppReplicaServerIDV1)
	})
	deploy("upgraded")
	answers := map[string]bool{}
	started := map[string]bool{}
	c.Wait("both replicas answer through the gateway", func() bool {
		for i, n := range c.Nodes[:2] {
			key := "workload/task/shop/web/server/" + ids[i] + "/r1"
			for _, id := range n.Engine.Containers(map[string]string{"org.sfc.key": key}) {
				if started[id] {
					continue
				}
				if stop, err := n.Engine.Serve(id, ":8080", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, ids[i]) })); err == nil {
					started[id] = true
					t.Cleanup(stop)
				}
			}
		}
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
		request.Host = host
		if response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request); err == nil {
			body, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				answers[string(body)] = true
			}
		}
		return answers[ids[0]] && answers[ids[1]]
	})
	c.Wait("the deploy is over", func() bool { _, s := app(); return s == "upgraded Succeeded" })
}
