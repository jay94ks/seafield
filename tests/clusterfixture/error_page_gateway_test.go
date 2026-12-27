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
	"sync/atomic"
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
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
	host := "api.example"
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
	for i, h := range []string{"notice.example"} {
		book, _ = c.Policy.IngressTree(c.State())
		c.Change(0, fmt.Sprint("domain", i), control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: h, Value: raw}}})
	}
	network, line := "lan", ""
	// errorsBlock is the `errors` of the line of the app "web".
	errorsBlock := ""
	document := func(app, name, env string) string {
		address := "host: " + name
		if line != "" {
			address = line
		}
		own := ""
		if app == "web" {
			own = errorsBlock
		}
		return "name: " + app + "\nx-sfc:\n  ingress:\n  - node: \"" + gateway + "\"\n    " + address + "\n    service: server\n    port: 8080\n    health: /readyz\n" + own +
			"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {V: \"" + env + "\"}\n    networks: {app: {}}\n    x-sfc: {nodes: [\"" + two[0] + "\"], ready: {http: /readyz, port: 8080}}\n" +
			"networks:\n  app: {external: true, name: " + network + "}\n"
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
	// uploaded gets how the app's read of an /upload body ended.
	uploaded := make(chan error, 1)
	// web answers its own name, or 500 on /broken; notice answers 503.
	serve := func(app string) {
		for _, container := range c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/" + app + "/server/" + ids[0] + "/r1"}) {
			if served[container] {
				continue
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if app == "notice" && r.URL.Path == "/slow" {
					w.Header().Set("Content-Type", "text/plain")
					io.WriteString(w, "slow")
					w.(http.Flusher).Flush()
					time.Sleep(5 * time.Second)
					io.WriteString(w, " notice")
					return
				}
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
				if r.URL.Path == "/upload" {
					_, err := io.Copy(io.Discard, r.Body)
					uploaded <- err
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
	c.Wait("the feature on", func() bool { return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppReplicaServerIDV1) })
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

	// The line's own `errors`: a fixed reply and another app of the tenant.
	c.Wait("error rules feature on", func() bool {
		return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppIngressErrorRulesV1)
	})
	errorsBlock = "    errors:\n    - match: [5xx]\n      to: app/notice/server:8080\n    - match: [disabled]\n      static: {status: 503, contentType: text/plain, body: file-off}\n"
	deploy("web", host, "web-file", "1f")
	c.Wait("the file's rule sends a 500 to the other app", func() bool { serve("web"); serve("notice"); return get("/broken") == "503 notice" })
	if got := get("/"); got != "200 web" {
		t.Fatal("with the file's rules: ", got)
	}
	rulesShown := func() string {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		_, admin := c.AdminSession()
		rows, _, err := apps.Page(catalog, admin.User, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			for _, rule := range r.ErrorRules {
				out = append(out, fmt.Sprintf("%s %v %s %v", r.App, rule.Match, rule.To, rule.Missing))
			}
		}
		return strings.Join(out, "; ")
	}
	if got, want := rulesShown(), "web [5xx] app/notice/server:8080 false; web [disabled] static 503 false"; got != want {
		t.Fatal("the file's rules show as ", got)
	}
	enable("file-off", false)
	c.Wait("the file's reply answers for the disabled app", func() bool { return get("/") == "503 file-off" })
	enable("file-on", true)
	c.Wait("the app answers before the next file", func() bool { serve("web"); return get("/") == "200 web" })
	// A target in another app answers a turned-off address, however long it
	// takes.
	errorsBlock = "    errors:\n    - match: [disabled]\n      to: app/notice/server:8080\n"
	deploy("web", host, "web-file-to", "1t")
	c.Wait("the file's target is set", func() bool { serve("web"); return get("/") == "200 web" })
	enable("file-off-to", false)
	c.Wait("the other app answers the turned-off address", func() bool { serve("notice"); return get("/") == "503 notice" })
	if got := get("/slow"); got != "200 slow notice" {
		t.Fatal("a slow answer of the file's target: ", got)
	}
	enable("file-on-to", true)
	c.Wait("the app answers after the file's rule", func() bool { serve("web"); return get("/") == "200 web" })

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
	// An upload still being sent when the app is turned off.
	body, feed := io.Pipe()
	defer body.Close()
	go func() {
		for {
			if _, err := io.WriteString(feed, strings.Repeat("u", 1024)); err != nil {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	up, _ := http.NewRequest(http.MethodPost, "http://"+address+"/upload", body)
	up.Host = host
	answered := make(chan string, 1)
	go func() {
		response, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(up)
		if err != nil {
			answered <- err.Error()
			return
		}
		defer response.Body.Close()
		answered <- fmt.Sprint(response.StatusCode)
	}()
	time.Sleep(time.Second)
	select {
	case got := <-answered:
		t.Fatal("the upload ended while the app was on: ", got)
	case err := <-uploaded:
		t.Fatal("the app's upload ended while it was on: ", err)
	default:
	}
	turned := time.Now()
	enable("off", false)
	select {
	case got := <-answered:
		t.Log("upload answered after", time.Since(turned).Round(100*time.Millisecond), got)
		if got == "200" {
			t.Fatal("the upload looks complete")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the upload outlived the disabled app")
	}
	select {
	case err := <-uploaded:
		if err == nil {
			t.Fatal("the app read the upload as complete")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the app did not see the upload end")
	}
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
	// The rule set by hand comes before the file's.
	c.Wait("the page answers for the disabled app", func() bool { return get("/") == "503 closed" })
	deploy("web", host, "web-2", "2")
	if got := get("/"); got != "503 closed" {
		t.Fatal("after a redeploy: ", got)
	}
	enable("on", true)
	c.Wait("the app answers again", func() bool { serve("web"); return get("/") == "200 web" })
	// Lines without `errors` take the file's rules away; the hand's stay.
	errorsBlock = ""
	deploy("web", host, "web-plain", "3")
	c.Wait("the file's rule is gone", func() bool { serve("web"); return strings.HasSuffix(get("/broken"), "web") })

	// A slot switched under load moves from one app to another without a
	// failed request.
	book, _ = c.Policy.IngressTree(c.State())
	c.Change(0, "domain-other", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "other.example", Value: raw}}})
	deploy("other", "other.example", "other-1", "1")
	both := tree.Address{Host: host, Path: "/sw"}
	to := func(app string, off bool) tree.Entry {
		target := tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: app, Service: "server", Port: 8080}
		return tree.Entry{ID: tree.EntryID(target), Target: target, Off: off}
	}
	web, other := to("web", false), to("other", true)
	value, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{web, other}})
	change("switched", tree.Op{Op: tree.OpSlotAdd, Address: both.String(), Value: value})
	c.Wait("the switched path answers", func() bool { serve("web"); serve("other"); return get("/sw") == "200 web" })
	var sent, failed atomic.Int64
	var first atomic.Value
	stop := make(chan struct{})
	var load sync.WaitGroup
	for range 8 {
		load.Add(1)
		go func() {
			defer load.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				got := get("/sw")
				sent.Add(1)
				if got != "200 web" && got != "200 other" {
					failed.Add(1)
					first.CompareAndSwap(nil, got)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	id := tree.SlotID(both, false, "")
	for i := range 6 {
		on, off := other, web
		if i%2 == 1 {
			on, off = web, other
		}
		book, _ = c.Policy.IngressTree(c.State())
		value, _ := json.Marshal(tree.SwitchValue{Off: []string{off.ID}, On: []string{on.ID}})
		c.Change(0, fmt.Sprint("switch", i), control.IngressSlotControlAction, book.Tree.Slots[id].Revision, control.IngressTreeChange{Scope: "shop", Slot: id, Ops: []tree.Op{{Op: tree.OpSwitch, Slot: id, Value: value}}})
		c.Wait("the switch is served", func() bool { return get("/sw") == "200 "+on.Target.Name })
		time.Sleep(time.Second)
	}
	close(stop)
	load.Wait()
	t.Log("requests across six switches:", sent.Load(), "failed:", failed.Load())
	if failed.Load() != 0 {
		t.Fatal("first failure: ", first.Load())
	}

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

	// Maintenance stands an app on another network, whose only line opens no
	// address, in for every address of two apps.
	c.Wait("maintenance feature on", func() bool { return c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppMaintenanceV1) })
	enable("on-again", true)
	c.Wait("web answers before maintenance", func() bool { serve("web"); return get("/") == "200 web" })
	resources, err = c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	var sideNodes []tenancy.TUNNode
	for i, n := range two {
		sideNodes = append(sideNodes, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "side", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.198.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.198.%d.1", i+1)), MTU: 1280}}})
	}
	c.Change(0, "side", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "side", Members: sideNodes})
	c.Change(0, "side-dns", "configure-network-dns", c.State().Object(services.ManagedDNSKey("shop", "side")).Revision, services.ManagedDNSDefinition{Schema: 1, Tenant: "shop", Network: "side", Policy: services.ManagedDNSPolicy{Enabled: true, Upstreams: []netip.AddrPort{}, Zone: "side.sfc.test.", TTL: 10, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, MaxQueries: 64, MaxCacheEntries: 64, MaxResponseBytes: 4096, MaxConnections: 16, RequestTimeoutMS: 5000}})
	network, line = "side", "gateway: none"
	deploy("stand", "stand.example", "stand-1", "1")
	network, line = "lan", ""
	open := func(h, path string) (chan time.Time, func()) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+path, nil)
		request.Host = h
		request.Header.Set("Accept", "text/event-stream")
		response, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(response.Body, make([]byte, 8)); err != nil {
			t.Fatal("stream of ", h, ": ", response.Status, err)
		}
		done := make(chan time.Time, 1)
		go func() {
			_, _ = io.Copy(io.Discard, response.Body)
			done <- time.Now()
		}()
		return done, func() { _ = response.Body.Close() }
	}
	maintain := func(id, app string, on bool) {
		t.Helper()
		op := tree.Op{Op: tree.OpMaintenanceClear, Address: "shop/" + app}
		if on {
			value, _ := json.Marshal(tree.MaintenanceValue{Target: &tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "stand", Service: "server", Port: 8080}})
			op = tree.Op{Op: tree.OpMaintenanceSet, Address: "shop/" + app, Value: value}
		}
		change(id, op)
	}
	ends := func(what string, done chan time.Time) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(40 * time.Second):
			t.Fatal(what, " did not end")
		}
	}
	at := func(h string) string { was := host; host = h; defer func() { host = was }(); return get("/") }
	client, session := c.AdminSession()
	// What `maintenance on` reads of the stand-in before it is turned on.
	noticeTarget := tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "stand", Service: "server", Port: 8080}
	c.Wait("the stand-in is healthy on web's node", func() bool {
		serve("stand")
		h, err := client.StandInHealth(ctx, c.Peer(0), session, 30*time.Second, "shop", "web", noticeTarget)
		return err == nil && h.Text() == "healthy"
	})
	absent := noticeTarget
	absent.Port = 9
	if h, err := client.StandInHealth(ctx, c.Peer(0), session, 30*time.Second, "shop", "web", absent); err != nil || len(h.Missing) == 0 || len(h.Missing) != len(h.Nodes) {
		t.Fatalf("a port no line has: %+v %v", h, err)
	}
	if got := at("stand.example"); !strings.HasPrefix(got, "404") {
		t.Fatal("a line without a gateway answers: ", got)
	}
	webStream, _ := open(host, "/events")
	maintain("web-on", "web", true)
	ends("web's stream at maintenance on", webStream)
	c.Wait("the stand-in answers for web", func() bool { serve("stand"); return get("/") == "200 stand" })
	if got := at("other.example"); got != "200 other" {
		t.Fatal("other app during web's maintenance: ", got)
	}
	standStream, closeStand := open(host, "/events")
	defer closeStand()
	deploy("web", "api.example", "web-3", "3")
	if got := get("/"); got != "200 stand" {
		t.Fatal("web after a redeploy in maintenance: ", got)
	}
	select {
	case <-standStream:
		t.Fatal("a redeploy cut the stand-in's stream")
	default:
	}
	maintain("other-on", "other", true)
	c.Wait("the stand-in answers for other", func() bool { return at("other.example") == "200 stand" })
	otherStream, closeOther := open("other.example", "/events")
	defer closeOther()
	maintain("web-off", "web", false)
	ends("web's stand-in stream at maintenance off", standStream)
	select {
	case <-otherStream:
		t.Fatal("web's maintenance off ended a stream of other's")
	case <-time.After(3 * time.Second):
	}
	c.Wait("web answers again", func() bool { serve("web"); return get("/") == "200 web" })

	// A second line of web goes from gateway: none to a normal line and
	// back without a failed request on its other address.
	second := func(lines string) string {
		return "host: " + host + "\n    service: server\n    port: 8080\n    health: /readyz\n  - node: \"" + gateway + "\"\n    " + lines
	}
	line = second("gateway: none")
	deploy("web", host, "web-4", "3")
	stop, polled := make(chan struct{}), make(chan []string, 1)
	want := host
	go func() {
		var failed []string
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		for {
			select {
			case <-stop:
				polled <- failed
				return
			case <-time.After(20 * time.Millisecond):
			}
			request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
			request.Host = want
			response, err := client.Do(request)
			if err != nil {
				failed = append(failed, err.Error())
				continue
			}
			if response.StatusCode != http.StatusOK {
				failed = append(failed, response.Status)
			}
			_ = response.Body.Close()
		}
	}()
	line = second("host: stand.example")
	deploy("web", host, "web-5", "3")
	line = second("gateway: none")
	deploy("web", host, "web-6", "3")
	close(stop)
	if failed := <-polled; len(failed) != 0 {
		t.Fatal("requests failed while a line changed: ", len(failed), failed[0])
	}
	if got := at("stand.example"); !strings.HasPrefix(got, "404") {
		t.Fatal("the line without a gateway answers: ", got)
	}

	// `app down` in maintenance keeps the addresses answering the notice,
	// also with the notice app's only line, `gateway: none`, left on the node
	// and after that node's sfcd restarts.
	down := func(app, id string) {
		t.Helper()
		revision, _ := status(app)
		request := control.AppDown{Tenant: "shop", App: app, Operation: id}
		apps, _ := c.Policy.Apps(c.State())
		for _, r := range apps.Records() {
			if r.App == app {
				request.Target = r.DownTarget
			}
		}
		c.Change(0, id, "down-app", revision, request)
		c.Wait(id, func() bool {
			serve(app)
			_, s := status(app)
			return strings.HasSuffix(s, " Retired") && len(c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/" + app + "/server/" + ids[0] + "/r1"})) == 0
		})
	}
	notice := func(what string, during func()) {
		t.Helper()
		stop, polled := make(chan struct{}), make(chan []string, 1)
		want := host
		go func() {
			var failed []string
			client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for {
				select {
				case <-stop:
					polled <- failed
					return
				case <-time.After(20 * time.Millisecond):
				}
				request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/", nil)
				request.Host = want
				response, err := client.Do(request)
				if err != nil {
					failed = append(failed, err.Error())
					continue
				}
				body, _ := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if answer := fmt.Sprintf("%d %s", response.StatusCode, body); answer != "200 stand" {
					failed = append(failed, answer)
				}
			}
		}()
		during()
		close(stop)
		if failed := <-polled; len(failed) != 0 {
			t.Fatal(what, ": answers other than the notice: ", len(failed), " first ", failed[0])
		}
	}
	line = ""
	maintain("other-off", "other", false)
	down("other", "other-down")
	maintain("web-on2", "web", true)
	c.Wait("the notice for web", func() bool { serve("stand"); return get("/") == "200 stand" })
	notice("app down", func() {
		down("web", "web-down")
		time.Sleep(3 * time.Second)
	})
	if h, err := client.StandInHealth(ctx, c.Peer(0), session, 30*time.Second, "shop", "web", noticeTarget); err != nil || h.Text() != "the app is down" {
		t.Fatalf("a down app: %+v %v", h, err)
	}
	if err := c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	c.Wait("the notice after the gateway's restart", func() bool { serve("stand"); return get("/") == "200 stand" })
	notice("a deploy in maintenance", func() { deploy("web", host, "web-7", "4") })
	maintain("web-off2", "web", false)
	c.Wait("web answers after its deploy", func() bool { serve("web"); return get("/") == "200 web" })
	maintain("web-on3", "web", true)
	c.Wait("the notice again", func() bool { serve("stand"); return get("/") == "200 stand" })
	down("web", "web-down2")
	maintain("web-off3", "web", false)
	c.Wait("a down app out of maintenance has no address", func() bool {
		book, _ := c.Policy.IngressTree(c.State())
		for _, x := range book.Tree.Slots {
			if x.Auto != nil && x.Owner.Tenant == "shop" && x.Owner.App == "web" {
				return false
			}
		}
		return strings.HasPrefix(get("/"), "404")
	})

	// `app down` of an app with only such a line ends.
	down("stand", "stand-down")

}
