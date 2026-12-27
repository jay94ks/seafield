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

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// An error rule on an app's host answers for the app's disabled slot and for
// its 5xx replies, a redeploy of the app keeps it, and a target that is gone
// leaves the cluster's page.
func TestErrorRuleOnAppHost(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	two := []string{ids[0], ids[1]}
	gateway := ids[2]
	c := NewIsolatedIDs(t, ctx, ids, Gateway(gateway))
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
	for i, h := range []string{"notice.example"} {
		book, _ = c.Policy.IngressTree(c.State())
		c.Change(0, fmt.Sprint("domain", i), control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: h, Value: raw}}})
	}
	document := func(app, line, env string) string {
		return "name: " + app + "\nx-sfc:\n  ingress:\n  - node: \"" + gateway + "\"\n    host: " + line + "\n    service: server\n    port: 8080\n    health: /readyz\n" +
			"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {V: \"" + env + "\"}\n    networks: {app: {}}\n    x-sfc: {nodes: [\"" + two[0] + "\"], ready: {http: /readyz, port: 8080}}\n" +
			"networks:\n  app: {external: true, name: lan}\n"
	}
	status := func(app string) (uint64, string) {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range apps.Records() {
			if r.App == app {
				return r.Revision, r.Operation.ID + " " + r.Operation.Status
			}
		}
		return 0, ""
	}
	stops := map[string]func(){}
	served := map[string]bool{}
	// web answers its own name, or 500 on /broken; notice answers 503.
	serve := func(app string) {
		for _, container := range c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/" + app + "/server/" + ids[0] + "/r1"}) {
			if served[container] {
				continue
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if app == "notice" && r.URL.Path != "/readyz" {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				if r.URL.Path == "/slow" {
					w.Header().Set("Content-Type", "application/octet-stream")
					for range 300 {
						if _, err := io.WriteString(w, strings.Repeat("x", 1024)); err != nil {
							return
						}
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
							return
						case <-time.After(200 * time.Millisecond):
						}
					}
					return
				}
				if r.URL.Path == "/events" {
					w.Header().Set("Content-Type", "text/event-stream")
					for r.Context().Err() == nil {
						_, _ = io.WriteString(w, "data: "+app+"\n\n")
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
						case <-time.After(200 * time.Millisecond):
						}
					}
					return
				}
				if app == "web" && r.URL.Path == "/broken" {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = io.WriteString(w, app)
			})
			if stop, err := c.Nodes[0].Engine.Serve(container, ":8080", handler); err == nil {
				served[container], stops[app] = true, stop
				t.Cleanup(stop)
			}
		}
	}
	deploy := func(app, line, id, env string) {
		t.Helper()
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(document(app, line, env)), Deployment: "prod"})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: app, Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: app, Deployment: "prod", Upload: id, Operation: id}
		revision, _ := status(app)
		if revision == 0 {
			target := control.AppCreateTarget(c.ID, "shop", app, "prod")
			begin.Target = &target
		}
		c.Change(0, id, "begin-app", revision, begin)
		c.Wait("deploy "+id, func() bool { serve(app); _, s := status(app); return s == id+" Succeeded" })
	}
	get := func(path string) string {
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+path, nil)
		request.Host = host
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Do(request)
		if err != nil {
			return err.Error()
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return fmt.Sprintf("%d %s", response.StatusCode, body)
	}
	c.Wait("app facts on", func() bool { return control.AppFactsActive(c.State()) })
	deploy("web", host, "web-1", "1")
	deploy("notice", "notice.example", "notice-1", "1")
	c.Wait("the app answers", func() bool { serve("web"); return get("/") == "200 web" })

	point := tree.Address{Host: host, Path: "/"}
	page := tree.SlotID(point, true, "page")
	change := func(id string, ops ...tree.Op) {
		t.Helper()
		book, err := c.Policy.IngressTree(c.State())
		if err != nil {
			t.Fatal(err)
		}
		c.Change(0, id, control.IngressTreeChangeAction, book.Roots["shop"], control.IngressTreeChange{Scope: "shop", Ops: ops})
	}
	rule := func(match ...string) tree.Op {
		value, _ := json.Marshal(tree.ErrorValue{Kind: tree.PointHost, Rule: tree.ErrorRule{Match: match, To: page}})
		return tree.Op{Op: tree.OpErrorAdd, Address: point.String(), Value: value}
	}
	slot := func(v tree.SlotValue) tree.Op {
		v.Internal, v.Name = true, "page"
		value, _ := json.Marshal(v)
		return tree.Op{Op: tree.OpSlotAdd, Address: point.String(), Value: value}
	}
	enable := func(id string, on bool) {
		t.Helper()
		book, err := c.Policy.IngressTree(c.State())
		if err != nil {
			t.Fatal(err)
		}
		s := book.Tree.Slots[tree.SlotID(point, false, "")]
		value, _ := json.Marshal(tree.EnableValue{On: on})
		c.Change(0, id, control.IngressSlotControlAction, s.Revision, control.IngressTreeChange{Scope: "shop", Slot: s.ID, Ops: []tree.Op{{Op: tree.OpEnable, Slot: s.ID, Value: value}}})
	}

	change("page", slot(tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 503, Body: []byte("closed")}}), rule("disabled"))
	// A stream open on the app, ended by turning the app off.
	request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/events", nil)
	request.Host = host
	request.Header.Set("Accept", "text/event-stream")
	stream, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if _, err := io.ReadFull(stream.Body, make([]byte, 8)); err != nil {
		t.Fatal("stream: ", err)
	}
	ended := make(chan time.Time, 1)
	go func() {
		_, _ = io.Copy(io.Discard, stream.Body)
		ended <- time.Now()
	}()
	select {
	case <-ended:
		t.Fatal("the stream ended while the app was on")
	case <-time.After(3 * time.Second):
	}
	// An ordinary download still running when the app is turned off.
	long, _ := http.NewRequest(http.MethodGet, "http://"+address+"/slow", nil)
	long.Host = host
	download, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(long)
	if err != nil {
		t.Fatal(err)
	}
	defer download.Body.Close()
	broken := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, download.Body)
		broken <- err
	}()
	turned := time.Now()
	enable("off", false)
	select {
	case at := <-ended:
		t.Log("stream ended after", at.Sub(turned).Round(100*time.Millisecond))
	case <-time.After(15 * time.Second):
		t.Fatal("the stream outlived the disabled app")
	}
	select {
	case err := <-broken:
		if err == nil {
			t.Fatal("the download looks complete")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the download outlived the disabled app")
	}
	c.Wait("the page answers for the disabled app", func() bool { return get("/") == "503 closed" })
	deploy("web", host, "web-2", "2")
	if got := get("/"); got != "503 closed" {
		t.Fatal("after a redeploy: ", got)
	}
	enable("on", true)
	c.Wait("the app answers again", func() bool { serve("web"); return get("/") == "200 web" })

	// The app's own 5xx goes to another app, whose 5xx is not replaced again.
	remove, _ := json.Marshal(tree.ErrorValue{Kind: tree.PointHost, Index: 0})
	change("to-app", tree.Op{Op: tree.OpErrorRemove, Address: point.String(), Value: remove},
		tree.Op{Op: tree.OpSlotRemove, Slot: page},
		slot(tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "notice", Service: "server", Port: 8080}}}}),
		rule("5xx", "disabled"))
	c.Wait("the other app answers for a 500", func() bool { serve("notice"); return get("/broken") == "503 notice" })
	if got := get("/"); got != "200 web" {
		t.Fatal(got)
	}
	// The target gone: the cluster's answer, not a hang and not the failed app.
	stops["notice"]()
	enable("off-again", false)
	c.Wait("the cluster answers", func() bool {
		got := get("/")
		return strings.HasPrefix(got, "50") && !strings.HasSuffix(got, " web")
	})
	t.Log("target gone:", strings.SplitN(get("/"), "\n", 2)[0])
}
