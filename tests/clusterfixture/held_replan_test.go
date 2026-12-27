// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// While a deploy waits for its image tags, another app takes the address its
// plan chose for a new service. The deploy is planned again and finishes.
func TestHeldDeployWhoseAddressAnotherAppTookFinishes(t *testing.T) {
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
	digest := registry.push("prod", "first")
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	x.c.Nodes[0].Engine.Publish(cfg, digest)
	service := func(name, image string) string {
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + x.c.Nodes[0].ID + "}\n"
	}
	document := func(app, services string) string {
		return "name: " + app + "\nservices:\n" + services + "networks:\n  app: {external: true, name: lan}\n"
	}
	tag := registry.host + "/web:prod"
	// accept begins app's deployment id, again while the app's own reports
	// move its revision.
	accept := func(app, id, services string) {
		artifact := x.c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(document(app, services)), Deployment: "prod"})
		x.c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: app, Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			x.c.Change(0, fmt.Sprintf("%s-part-%d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: app, Deployment: "prod", Upload: id, Operation: id}
		try := 0
		x.c.Wait("deploy "+id+" accepted", func() bool {
			apps, err := x.c.Policy.Apps(x.state())
			if err != nil {
				t.Fatal(err)
			}
			expected := uint64(0)
			target := control.AppCreateTarget(x.c.ID, "shop", app, "prod")
			begin.Target = &target
			for _, record := range apps.Records() {
				if record.App == app {
					expected, begin.Target = record.Revision, record.BeginTarget
				}
			}
			try++
			code, err := x.c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
			return err == nil && code == state.Applied
		})
	}
	execution := func(app string) (deployment.Execution, bool) {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			t.Fatal(err)
		}
		return apps.Execution("shop", app)
	}
	succeeded := func(app string) {
		done := false
		defer func() {
			if !done {
				e, _ := execution(app)
				t.Log(app, e.ActiveOperation(), e.Status(), e.TagHeld(), e.Waiting(uint64(time.Now().Unix()), 8), e.Failures(8), e.StageStatuses(16))
			}
		}()
		x.c.Wait(app+" succeeded", func() bool {
			e, ok := execution(app)
			done = ok && e.Status() == "Succeeded"
			return done
		})
	}
	accept("web", "held-1", service("first", tag))
	succeeded("web")

	registry.stall.Store(true)
	accept("web", "held-2", service("first", tag)+service("second", tag))
	if e, _ := execution("web"); !e.TagHeld() {
		t.Fatal("not held", e.Status())
	}
	accept("other", "other", service("first", digest))
	succeeded("other")
	registry.stall.Store(false)

	// Every step having a result, the containers exist.
	x.c.Wait("the deploy leaves its hold and applies its steps", func() bool {
		e, ok := execution("web")
		if !ok || e.ActiveOperation() != "held-2" || e.TagHeld() {
			return false
		}
		for _, step := range e.Steps() {
			if stage, _ := e.Stage(step.Key); stage.Result == nil && !stage.Noop {
				return false
			}
		}
		return true
	})
	held, _ := execution("web")
	other, _ := execution("other")
	if a, b := address(held, "second"), address(other, "first"); a == "" || a == b {
		t.Fatal("the new service took the other app's address", a, b)
	}
}

func address(e deployment.Execution, service string) string {
	for _, step := range e.Steps() {
		var compose deployment.ComposeService
		if step.Kind == "task" && strings.HasSuffix(step.Key, "/"+service) && json.Unmarshal(step.Goal, &compose) == nil {
			return compose.Networks["app"].IPv4
		}
	}
	return ""
}
