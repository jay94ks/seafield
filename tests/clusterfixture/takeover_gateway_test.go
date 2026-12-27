// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A deploy whose new container never answers is taken over by a corrected
// one, and every request through the gateway is answered all along.
func TestGatewayKeepsServingThroughATakeover(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	ids := ServerIDs(2)
	c := NewIsolatedIDs(t, ctx, ids, Gateway(ids[1]))
	// The plan reads a node's gateways from the cluster record, which an
	// administrator sets from the node's own preflight (set-node-gateways).
	host, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateways-node-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: c.Nodes[1].ID, External: &external})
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
	// The first deploy begins after the cluster turned fact observations on,
	// as on a cluster that has run for a while.
	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	gatewayApp(t, c, "web.example")
	containers := func() []string {
		return c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
	}
	answer := func(body string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				_, _ = w.Write([]byte(body))
			}
		})
	}
	var stops []func()
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	serve := func(ref, body string) {
		c.Wait("a responder in the container of "+body, func() bool {
			stop, err := c.Nodes[0].Engine.Serve(ref, ":8080", answer(body))
			if err != nil {
				return false
			}
			stops = append(stops, stop)
			return true
		})
	}
	request := func() (int, string, error) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.Host = "web.example"
		res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			return 0, "", err
		}
		raw, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		return res.StatusCode, string(raw), err
	}
	original := containers()[0]
	serve(original, "one")
	c.Wait("the gateway serves web.example", func() bool {
		code, _, err := request()
		return err == nil && code == http.StatusOK
	})
	var mu sync.Mutex
	var failed []string
	total := 0
	done := make(chan struct{})
	var hammer sync.WaitGroup
	hammer.Add(1)
	go func() {
		defer hammer.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			code, body, err := request()
			mu.Lock()
			total++
			if err != nil || code != http.StatusOK {
				failed = append(failed, time.Now().Format("15:04:05.000")+" "+body+" "+http.StatusText(code))
			}
			mu.Unlock()
		}
	}()
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	t.Log("deploying two")
	gatewayDeploy(t, c, "gw-web-2", "web.example", image, "two")
	c.Wait("the new container runs beside the original", func() bool { return len(containers()) == 2 })
	t.Log("two runs beside")
	stuck := slices.DeleteFunc(containers(), func(ref string) bool { return ref == original })[0]
	time.Sleep(3 * time.Second)
	t.Log("deploying three")
	gatewayDeploy(t, c, "gw-web-3", "web.example", image, "three")
	var corrected string
	c.Wait("the corrected container replaces the stuck one", func() bool {
		for _, ref := range containers() {
			if ref != original && ref != stuck {
				corrected = ref
			}
		}
		return corrected != "" && !slices.Contains(containers(), stuck)
	})
	t.Log("three created")
	serve(corrected, "three")
	c.Wait("the corrected container serves alone", func() bool {
		_, body, err := request()
		apps, e := c.Policy.Apps(c.State())
		if e != nil {
			t.Fatal(e)
		}
		execution, _ := apps.Execution("shop", "web")
		return err == nil && body == "three" && len(containers()) == 1 && execution.Status() == "Succeeded" && len(execution.AbandonedOpen()) == 0
	})
	close(done)
	hammer.Wait()
	if len(failed) != 0 {
		t.Fatalf("%d of %d requests failed: %v", len(failed), total, failed[:min(len(failed), 10)])
	}
	t.Log(total, "requests answered")
}
