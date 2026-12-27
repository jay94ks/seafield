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

	"github.com/jay94ks/seafield/internal/buildinfo"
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
// the cluster, changes keep applying, and an app deploys and runs.
//
// The restarted nodes are an OLD build: they leave out every feature outside
// the baseline (Without), except the line's compat feature, so the cluster's feature set is the baseline and no
// change may record a feature as used. Node-0 keeps the current build with
// all of its non-baseline features: a cluster whose nodes all run the current
// build legitimately records those (every 0.1.2.x feature), which this test
// must not mistake for a gating failure. The gating paths (FEATURE_UNAVAILABLE
// while a member lacks a feature, an old build refusing a log that uses a
// feature) are checked elsewhere, through Without.
func TestRollingUpgradeMixedBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(3))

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
	var gated []string // the features an old build does not have
	for _, f := range buildinfo.Own.List() {
		// A build of this release line always carries the line's compat
		// feature (SFCP refuses a peer of another compat version), so an "old
		// build" of the line leaves it in.
		if !buildinfo.Baseline(f) && f != buildinfo.AppCompatFeature() {
			gated = append(gated, f.String())
		}
	}
	if len(gated) == 0 {
		t.Fatal("the build has no feature outside the baseline: the test would not be mixed")
	}
	if err := c.Restart(1, gated...); err != nil {
		t.Fatal("restart node-1", err)
	}
	domain(1, "a.example")
	mixedDeploy(t, c)
	if err := c.Restart(2, gated...); err != nil {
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
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[0].Engine.Publish(cfg, image)
	doc := "name: web\nservices:\n  web:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {ipv4_address: 10.199.1.10}}\n    x-sfc: {node: " + ServerID(0) + "}\nnetworks:\n  app: {external: true, name: lan}\n"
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
