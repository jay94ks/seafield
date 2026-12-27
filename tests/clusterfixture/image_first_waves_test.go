// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// Two stop-first waves on two servers: each wave waits for its own server's
// image, and the server that lacks one keeps its original.
func TestEachWaveWaitsForItsOwnServersImage(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(2))
	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{c.Nodes[0].ID, c.Nodes[1].ID}))
	var members []tenancy.TUNNode
	for i, n := range c.Nodes {
		for _, scope := range []string{"", "shop"} {
			c.Change(0, fmt.Sprintf("quota-%d%s", i, scope), "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n.ID, Capacity: workload.Resources{CPU: 2e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
		}
		subnet := netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1))
		members = append(members, tenancy.TUNNode{Node: n.ID, Pools: []tenancy.Subnet{{ID: fmt.Sprintf("pool-%d", i), Prefix: subnet, Gateway: subnet.Addr().Next(), MTU: 1280}}})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: members})
	image := func(digit string) string { return "docker.io/library/nginx@sha256:" + strings.Repeat(digit, 64) }
	publish := func(node int, digit string) {
		var cfg dockerspec.DockerOCIImage
		cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
		c.Nodes[node].Engine.Publish(cfg, image(digit))
	}
	publish(0, "a")
	publish(1, "a")
	// Fixed addresses make both replacements stop their original first.
	deploy := func(id, digit string) {
		t.Helper()
		doc := "name: web\nservices:\n"
		for i, name := range []string{"left", "right"} {
			doc += fmt.Sprintf("  %s:\n    image: %s\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {ipv4_address: 10.199.%d.20}}\n    x-sfc: {node: %s}\n", name, image(digit), i+1, c.Nodes[i].ID)
		}
		doc += "networks:\n  app: {external: true, name: lan}\n"
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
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
	container := func(node int) string {
		found := c.Nodes[node].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + []string{"left", "right"}[node]})
		if len(found) != 1 {
			return ""
		}
		return found[0]
	}
	execution := func() deployment.Execution {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		return e
	}
	succeeded := func(id string) func() bool {
		return func() bool { e := execution(); return e.ActiveOperation() == id && e.Status() == "Succeeded" }
	}
	deploy("first", "a")
	c.Wait("first deploy", succeeded("first"))
	originals := [2]string{container(0), container(1)}
	// Only node-0 can get the new image.
	publish(0, "b")
	deploy("second", "b")
	c.Wait("a wave waits for node-1", func() bool {
		_, images, ok := execution().Fetching()
		return ok && images[0].Node == c.Nodes[1].ID
	})
	time.Sleep(8 * time.Second)
	if container(1) != originals[1] {
		t.Fatal("the original of the server without the image was touched")
	}
	publish(1, "b")
	c.Wait("second deploy", succeeded("second"))
	for i, before := range originals {
		if now := container(i); now == "" || now == before {
			t.Fatal("not replaced", i, before, now)
		}
	}
}
