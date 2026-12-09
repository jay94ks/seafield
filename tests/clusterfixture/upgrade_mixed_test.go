// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// TestMain lets NewIsolated run its child nodes.
func TestMain(m *testing.M) { Main(m) }

// A rolling restart on a real three-node cluster (devel/design/upgrades.md
// 3-5, 3-8 U6b): each node is restarted in turn while the other two keep
// the cluster, changes keep applying, and an app deploys and runs. 0.1.0
// has no feature outside its baseline (buildinfo.Baseline), so there is no
// gated change to refuse here; the gating paths (FEATURE_UNAVAILABLE while
// a member lacks a feature, features-used, an old build refusing a log
// that uses a feature) were checked while the 0.1.0 sets went through
// v2-v4 (Jay 2026-12-01 16:12-16:14 KST) and come back with the first
// feature after 0.1.0, through Without.
func TestRollingUpgradeMixedBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := NewIsolated(t, ctx, 3)

	root := func() uint64 {
		book, err := c.Policy.IngressTree(c.State())
		if err != nil {
			t.Fatal(err)
		}
		return book.Roots[control.IngressClusterScope]
	}
	domain := func(i int, host string) {
		raw, err := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})
		if err != nil {
			t.Fatal(err)
		}
		c.Change(i, "domain-"+host, control.IngressTreeChangeAction, root(), control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: host, Value: raw}}})
	}
	domain(0, "shop.example")
	if err := c.Restart(1); err != nil {
		t.Fatal("restart node-1", err)
	}
	domain(1, "a.example")
	mixedDeploy(t, c)
	if err := c.Restart(2); err != nil {
		t.Fatal("restart node-2", err)
	}
	domain(2, "b.example")
	if used, _ := c.State().FeaturesUsed(); !used.Empty() {
		t.Fatalf("baseline changes recorded features %s", used)
	}
}

// mixedDeploy deploys an app on node-0 as `sfcli app up` does (plan,
// upload, accept) and waits for its container.
func mixedDeploy(t *testing.T, c *Cluster) {
	t.Helper()
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{"node-0"}))
	for _, scope := range []string{"", "shop"} {
		c.Change(0, "quota-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: "node-0", Capacity: workload.Resources{CPU: 2e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 8, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	lan := tenancy.TUNNode{Node: "node-0", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.199.1.0/24"), Gateway: netip.MustParseAddr("10.199.1.1"), MTU: 1280}}}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: []tenancy.TUNNode{lan}})
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[0].Engine.Publish(cfg, image)
	doc := "name: web\nservices:\n  web:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {ipv4_address: 10.199.1.10}}\n    x-sfc: {node: node-0}\nnetworks:\n  app: {external: true, name: lan}\n"
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
	id := "mixed-web"
	c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
	c.Change(0, id+"-accept", "begin-app", 0, control.AppBegin{Target: &target, Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id})
	c.Wait("web container on node-0", func() bool {
		return len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})) == 1
	})
}
