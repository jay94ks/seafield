// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// swapped waits for a second container beside the running one, answers for
// it, and waits until the deploy succeeded with it alone.
func (x *stopFirst) swapped(body string) {
	x.t.Helper()
	before := x.containers()
	var next string
	x.c.Wait("a container beside the running one for "+body, func() bool {
		for _, ref := range x.containers() {
			if !slices.Contains(before, ref) {
				next = ref
			}
		}
		return next != ""
	})
	x.serve(next, body)
	x.c.Wait("the deploy of "+body+" succeeds", func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			x.t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		code, got := x.request()
		now := x.containers()
		return e.Status() == "Succeeded" && code == http.StatusOK && got == body && len(now) == 1 && now[0] == next
	})
}

// The same file deployed again after its tag moved replaces the service side
// by side: every request is answered all along (app-surge-replan).
func TestMovedTagKeepsServing(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	registry := tagRegistry(t)
	x := stopFirstGateway(t)
	catalog, err := x.c.Policy.Catalog(x.state())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	x.c.Change(0, "trust-test-registry", "set-trust", tenant.Revision, control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: registry.host, Repository: "**"}}})
	publish := func(digest string) {
		var cfg dockerspec.DockerOCIImage
		cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
		x.c.Nodes[0].Engine.Publish(cfg, digest)
	}
	doc := "name: web\nx-sfc:\n  ingress:\n  - node: " + x.c.Nodes[1].ID + "\n    host: web.example\n    service: web\n    port: 8080\n    health: /readyz\nservices:\n  web:\n    image: " + registry.host + "/web:prod\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + x.c.Nodes[0].ID + ", ready: {http: /readyz, port: 8080}}\nnetworks:\n  app: {external: true, name: lan}\n"
	publish(registry.push("prod", "first"))
	gatewayAccept(t, x.c, "tag-1", doc)
	x.swapped("first")

	publish(registry.push("prod", "second"))
	gatewayAccept(t, x.c, "tag-2", doc)
	x.swapped("second")
	x.unbroken()

	// A corrected file takes over a deploy planned again for its tag, whose
	// new container never answers.
	publish(registry.push("prod", "third"))
	before := x.containers()
	gatewayAccept(t, x.c, "tag-3", doc)
	x.c.Wait("the container of the moved tag beside the running one", func() bool { return len(x.containers()) == len(before)+1 })
	time.Sleep(5 * time.Second)
	stuck := x.containers()
	gatewayAccept(t, x.c, "tag-4", strings.Replace(doc, "    networks:", "    environment: {MODE: corrected}\n    networks:", 1))
	var next string
	x.c.Wait("the container of the corrected file", func() bool {
		for _, ref := range x.containers() {
			if !slices.Contains(stuck, ref) {
				next = ref
			}
		}
		return next != ""
	})
	x.serve(next, "corrected")
	x.c.Wait("the corrected file is served alone", func() bool {
		code, got := x.request()
		return code == http.StatusOK && got == "corrected" && len(x.containers()) == 1
	})
	x.unbroken()
}
