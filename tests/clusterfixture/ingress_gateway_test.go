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
	"strconv"
	"strings"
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

// gatewayApp deploys app web (tenant shop) with its container on node-0 and
// one ingress line on gateway node-1, and starts a responder in the
// container's namespace. It returns when the container runs.
func gatewayApp(t *testing.T, c *Cluster, host string) {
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
	gatewayDeploy(t, c, "gw-web", host, image, "one")
	c.Wait("web container on node-0", func() bool {
		return len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})) == 1
	})
}

// gatewayDeploy plans, uploads and accepts gatewayApp's app with MODE=mode.
func gatewayDeploy(t *testing.T, c *Cluster, id, host, image, mode string) {
	t.Helper()
	gatewayDeployAt(t, c, id, host, image, mode, "{}")
}

// gatewayDeployAt is gatewayDeploy with the web service's network attachment.
func gatewayDeployAt(t *testing.T, c *Cluster, id, host, image, mode, attachment string) {
	t.Helper()
	doc := "name: web\nx-sfc:\n  ingress:\n  - node: " + c.Nodes[1].ID + "\n    host: " + host + "\n    service: web\n    port: 8080\n    health: /readyz\nservices:\n  web:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + mode + "}\n    networks: {app: " + attachment + "}\n    x-sfc: {node: " + c.Nodes[0].ID + ", ready: {http: /readyz, port: 8080}}\nnetworks:\n  app: {external: true, name: lan}\n"
	gatewayAccept(t, c, id, doc)
}

// gatewayAccept plans, uploads and accepts doc as gatewayApp's app.
func gatewayAccept(t *testing.T, c *Cluster, id, doc string) {
	t.Helper()
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
	c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
	// The app's own reports move its revision, so each try names the one it
	// has now.
	try := 0
	c.Wait("deploy "+id+" accepted", func() bool {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		expected := uint64(0)
		if records := apps.Records(); len(records) == 1 {
			// sfcli names the accepted app as its CAS target, so the app's
			// own reports between the read and the commit do not refuse it.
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

// startGatewayApp starts the two-node cluster of the gateway scenario: the
// app web on node-0, its ingress line on gateway node-1 and a responder in
// the container. It returns the cluster and the gateway's address.
func startGatewayApp(t *testing.T, timeout time.Duration) (*Cluster, string) {
	t.Helper()
	return startGatewayAppWith(t, timeout)
}

// startGatewayAppWith is startGatewayApp with more listeners on the gateway
// (each address host:port, the port added to the gateway's ports).
func startGatewayAppWith(t *testing.T, timeout time.Duration, more ...ingress.Listener) (*Cluster, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	c := NewIsolatedIDs(t, ctx, ServerIDs(2), Gateway(ServerID(1)))
	host := gatewayOn(t, c, more...)
	gatewayApp(t, c, "web.example")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			return
		}
		_, _ = w.Write([]byte("hello from web"))
	})
	var stop func()
	c.Wait("the responder starts in the web container", func() bool {
		refs := c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
		if len(refs) != 1 {
			return false
		}
		var err error
		stop, err = c.Nodes[0].Engine.Serve(refs[0], ":8080", handler)
		return err == nil
	})
	t.Cleanup(stop)
	return c, host
}

// gatewayOn makes node-1 of c a gateway and gives tenant shop the domain
// web.example. It returns the gateway's address.
func gatewayOn(t *testing.T, c *Cluster, more ...ingress.Listener) string {
	t.Helper()
	// The plan reads a node's gateways from the cluster record, which an
	// administrator sets from the node's own preflight (set-node-gateways).
	host, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	for _, l := range more {
		l.Address = host + ":" + l.Address
		_, port, _ := net.SplitHostPort(l.Address)
		n, _ := strconv.Atoi(port)
		external.Ports = append(external.Ports, uint16(n))
		external.Listeners = append(external.Listeners, l)
	}
	c.Change(0, "gateways-node-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: ServerID(1), External: &external})
	// The host's domain belongs to the tenant, so its app may map it.
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	rawDomain, err := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "domain-web.example", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "web.example", Value: rawDomain}}})
	return host
}

// getWeb requests web.example through the gateway at host.
func getWeb(host string) (int, string, error) {
	req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = "web.example"
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw), nil
}

// serves waits until the gateway answers web.example with the app's page.
func serves(c *Cluster, host string) {
	c.t.Helper()
	c.Wait("the gateway serves web.example", func() bool {
		status, body, err := getWeb(host)
		return err == nil && status == http.StatusOK && body == "hello from web"
	})
}

// The gateway fixture end to end: an app on node-0, its ingress line on
// gateway node-1, a responder in the container's namespace, and a request
// through the gateway's listener.
func TestGatewayServesAnAppOnAnotherNode(t *testing.T) {
	c, host := startGatewayApp(t, 90*time.Second)
	serves(c, host)
}

// A deploy replaces the container while requests keep coming: none fails,
// also while the new container is not healthy.
func TestGatewayServesTheOriginalUntilTheNewContainerIsHealthy(t *testing.T) {
	c, host := startGatewayApp(t, 3*time.Minute)
	serves(c, host)
	// A deploy whose new container never becomes healthy (nothing answers in
	// it): the gateway keeps sending to the running original.
	gatewayDeploy(t, c, "gw-web-2", "web.example", "docker.io/library/nginx@sha256:"+strings.Repeat("a", 64), "two")
	c.Wait("the new container runs beside the original", func() bool {
		return len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})) == 2
	})
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if status, _, err := getWeb(host); err != nil || status != http.StatusOK {
			t.Fatalf("the gateway answered %d (%v) while the original runs", status, err)
		}
	}
	// Once the new container answers, requests move to it and the original
	// leaves, with no failed request on the way.
	original := c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
	for _, ref := range original {
		if stopNew, err := c.Nodes[0].Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				_, _ = w.Write([]byte("hello from two"))
			}
		})); err == nil {
			defer stopNew()
		}
	}
	c.Wait("the new container serves alone", func() bool {
		status, body, err := getWeb(host)
		if err != nil || status != http.StatusOK {
			t.Fatalf("the gateway answered %d (%v) during the change", status, err)
		}
		return body == "hello from two" && len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})) == 1
	})
}

// TestIncident1917GatewayRestartServesAgain: the gateway restarts, its pool
// is empty, and the owner (which did not restart) sends its reports again, so
// the gateway serves without the owner restarting (#1917: only an owner
// restart brought the backend back).
func TestIncident1917GatewayRestartServesAgain(t *testing.T) {
	c, host := startGatewayApp(t, 150*time.Second)
	serves(c, host)
	if err := c.Restart(1); err != nil {
		t.Fatal(err)
	}
	serves(c, host)
}

// TestIncident1931ReportsThatDidNotArriveAreSentAgain: the gateway restarts
// with an empty pool while its link is cut, so the owner's reports fail; once
// the link is back they arrive without any node restarting and the gateway
// serves (#1931: a report that failed was treated as sent, and the backend
// stayed unavailable until the owner restarted).
func TestIncident1931ReportsThatDidNotArriveAreSentAgain(t *testing.T) {
	c, host := startGatewayApp(t, 150*time.Second)
	serves(c, host)
	if err := c.Restart(1); err != nil {
		t.Fatal(err)
	}
	c.Cut(1)
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if status, _, err := getWeb(host); err == nil && status == http.StatusOK {
			t.Fatal("the gateway serves with its link cut")
		}
	}
	c.Heal(1)
	serves(c, host)
}
