// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// A deploy that adds a service web now depends on: the new service starts
// next to the originals, and one web container runs throughout.
func TestRealServerDeployAddsADependency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("c", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[1].Engine.Publish(cfg, image)
	svc := func(name, mode, extra string) string {
		return " " + name + ":\n  image: " + image + "\n  cpus: 0.1\n  mem_limit: 16m\n  environment: {MODE: " + mode + "}\n" + extra + "  networks: {app: {}}\n  x-sfc: {node: " + srv1 + "}\n"
	}
	tail := "networks:\n app: {external: true, name: lan}\n"
	deploy := func(yaml string) {
		t.Helper()
		id := op()
		if code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": id, "yaml": yaml, "deployment": "prod"}); opState(t, code, out) != "applied" {
			t.Fatalf("deploy: %d %v", code, out)
		}
		c.Wait("deploy succeeded", func() bool {
			_, out := f.do("GET", "/api/v1/t/shop/apps", nil)
			app := out["items"].([]any)[0].(map[string]any)
			return app["operation"].(map[string]any)["status"] == "Succeeded"
		})
	}
	web := func() []string {
		return c.Nodes[1].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
	}
	deploy("name: web\nservices:\n" + svc("db", "one", "") + svc("web", "one", "  depends_on: [db]\n") + tail)
	before := web()
	if len(before) != 1 {
		t.Fatalf("first deploy: %v", before)
	}
	done := make(chan struct{})
	gap := make(chan bool, 1)
	go func() {
		lost := false
		for {
			select {
			case <-done:
				gap <- lost
				return
			case <-time.After(10 * time.Millisecond):
				running := c.Nodes[1].Engine.Running()
				lost = lost || !slices.ContainsFunc(web(), func(id string) bool { return slices.Contains(running, id) })
			}
		}
	}()
	// The new service needs a service that is replaced with web.
	deploy("name: web\nservices:\n" + svc("db", "two", "") + svc("first", "two", "  depends_on: [db]\n") + svc("web", "two", "  depends_on: [db, first]\n") + tail)
	c.Wait("the original container is gone", func() bool { now := web(); return len(now) == 1 && now[0] != before[0] })
	close(done)
	if <-gap {
		t.Fatal("no web container ran during the change")
	}
}

// The added service starts next to the originals, so the plan counts the
// original, the new and the added container: a node without room refuses the
// deploy instead of failing it.
func TestRealServerAddedDependencyNeedsRoom(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("c", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[1].Engine.Publish(cfg, image)
	// The node has 2 CPUs: web twice fits, web twice and first do not.
	svc := func(name, mode, extra string) string {
		return " " + name + ":\n  image: " + image + "\n  cpus: 0.9\n  mem_limit: 16m\n  environment: {MODE: " + mode + "}\n" + extra + "  networks: {app: {}}\n  x-sfc: {node: " + srv1 + "}\n"
	}
	tail := "networks:\n app: {external: true, name: lan}\n"
	deploy := func(yaml string) (int, map[string]any) {
		return f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": op(), "yaml": yaml, "deployment": "prod"})
	}
	code, out := deploy("name: web\nservices:\n" + svc("web", "one", "") + tail)
	if opState(t, code, out) != "applied" {
		t.Fatalf("deploy: %d %v", code, out)
	}
	c.Wait("deploy succeeded", func() bool {
		_, out := f.do("GET", "/api/v1/t/shop/apps", nil)
		app := out["items"].([]any)[0].(map[string]any)
		return app["operation"].(map[string]any)["status"] == "Succeeded"
	})
	code, out = deploy("name: web\nservices:\n" + svc("first", "two", "") + svc("web", "two", "  depends_on: [first]\n") + tail)
	if !strings.Contains(fmt.Sprint(out), "NODE_CAPACITY") {
		t.Fatalf("the full node did not refuse the plan: %d %v", code, out)
	}
	// Without the added service the same change fits.
	code, out = deploy("name: web\nservices:\n" + svc("web", "two", "") + tail)
	if opState(t, code, out) != "applied" {
		t.Fatalf("deploy without first: %d %v", code, out)
	}
}
