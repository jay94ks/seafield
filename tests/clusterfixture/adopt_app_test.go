// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// An exported app is registered through the second node, the way an import
// sends it, and the first deploy from its stored document brings it up with
// its dependency, the service and field value it kept, and its ingress line
// answering on a gateway-only node.
func TestAdoptedAppIsSentAndBroughtUp(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(2), Gateway(ServerID(1)))

	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd, cfg.Config.Env = "10001:10001", []string{"/web"}, []string{"PATH=/usr/bin"}
	c.Nodes[0].Engine.Publish(cfg, image)

	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{ServerID(0)}))
	for _, scope := range []string{"", "shop"} {
		c.Change(0, "quota-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: ServerID(0), Capacity: workload.Resources{CPU: 2e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 8, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	lan := tenancy.TUNNode{Node: ServerID(0), Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.199.1.0/24"), Gateway: netip.MustParseAddr("10.199.1.1"), MTU: 1280}}}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: []tenancy.TUNNode{lan}})

	host := gatewayOn(t, c)

	service := func(name, address, more string) string {
		return fmt.Sprintf("  %s:\n    image: %s\n    command: [/web]\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {ipv4_address: %s}}\n%s", name, image, address, more)
	}
	placed := "    x-sfc: {node: " + ServerID(0) + "}\n"
	const networks = "networks:\n  app: {external: true, name: lan}\n"
	d := control.AppAdoptionData{Tenant: "shop", App: "kept",
		Document: "name: kept\nx-sfc:\n  ingress:\n  - node: " + ServerID(1) + "\n    host: web.example\n    service: web\n    port: 8080\n    health: /readyz\nservices:\n" +
			service("web", "10.199.1.10", "    depends_on: [db]\n    x-sfc: {node: "+ServerID(0)+", ready: {http: /readyz, port: 8080}}\n") +
			service("db", "10.199.1.12", placed) + networks,
		LocalDocument: "services:\n" + service("extra", "10.199.1.11", placed) + networks,
		Overlays:      []deployment.AppFieldOverlay{{Path: []string{"services", "web", "environment", "A"}, Value: json.RawMessage(`"b"`), Revision: 1, Actor: "u-admin"}},
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	item := exportbundle.Adoption{Kind: "apps", OldID: "shop/kept", OldRevision: 7, BundleID: "bundle-1", Data: data}
	item.Digest = exportbundle.AdoptionDigest(item)
	c.Change(1, "item-begin", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "kept", Deployment: "kept", ID: "item", Length: len(data), Digest: sha256.Sum256(data)})
	for i := 0; i*deployment.ArtifactPartBytes < len(data); i++ {
		c.Change(1, fmt.Sprintf("item-part-%d", i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: "item", Index: i, Data: data[i*deployment.ArtifactPartBytes : min(len(data), (i+1)*deployment.ArtifactPartBytes)]})
	}
	item.Data = nil
	c.Change(1, "adopt", control.AdoptAppAction, 0, control.AppAdopt{Tenant: "shop", App: "kept", Operation: "adopt-item", Upload: "item", Adoption: item})

	artifact := c.PlanApp(1, "shop", control.AppPlanRequest{Document: []byte(d.Document), Project: "kept", Deployment: "kept", Node: ServerID(0)})
	plan, err := deployment.DecodeBlueprint(artifact)
	if err != nil {
		t.Fatal(err)
	}
	c.Change(1, "up-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "kept", Deployment: "kept", ID: "up", Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		c.Change(1, fmt.Sprintf("up-part-%d", i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: "up", Index: i, Data: artifact[i*deployment.ArtifactPartBytes : min(len(artifact), (i+1)*deployment.ArtifactPartBytes)]})
	}
	apps, err := c.Policy.Apps(c.State())
	if err != nil {
		t.Fatal(err)
	}
	inventory, ok := apps.Inventory("shop", "kept")
	if !ok {
		t.Fatal("not registered")
	}
	begin := control.AppBegin{Tenant: "shop", App: "kept", Deployment: "kept", Upload: "up", Operation: "up-op", DefaultNode: plan.CDDefaultNode()}
	if begin.Local, err = control.BeginLocal(plan); err != nil {
		t.Fatal(err)
	}
	c.Change(1, "up-begin", "begin-app", inventory.Revision(), begin)

	var stop func()
	c.Wait("the responder starts in the web container", func() bool {
		refs := c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/kept/web"})
		if len(refs) != 1 {
			return false
		}
		var err error
		stop, err = c.Nodes[0].Engine.Serve(refs[0], ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				_, _ = w.Write([]byte("hello from web"))
			}
		}))
		return err == nil
	})
	t.Cleanup(stop)
	c.Wait("every service runs", func() bool {
		for _, key := range []string{"web", "db", "extra"} {
			if len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/kept/" + key})) != 1 {
				return false
			}
		}
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			return false
		}
		e, ok := apps.Execution("shop", "kept")
		return ok && e.Status() == "Succeeded"
	})
	apps, err = c.Policy.Apps(c.State())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := apps.Execution("shop", "kept")
	b := e.Blueprint()
	input, err := b.OriginalDocument().EffectiveInput(b.Scope())
	if err != nil || input.Services["web"].Environment["A"] != "b" {
		t.Fatal("the kept field value is not applied", err)
	}
	serves(c, host)
}
