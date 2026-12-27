// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/tests/vaultfixture"
)

// A deploy that changes only the environment of a service that takes a secret:
// the running container serves until the new one runs with the same secret,
// and the deploy ends Succeeded with the original gone.
func TestRealServerSurgeWithSecrets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	vault := vaultfixture.Open(t)
	f, c := newRealFixture(t, ctx, 2, realVaultBackends(t, vault, "shop"))
	op := realOpID()
	realOpenShop(t, f, c, op)
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("c", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[1].Engine.Publish(cfg, image)
	doc := func(mode string) string {
		return "name: web\nservices:\n first:\n  image: " + image + "\n  cpus: 0.1\n  mem_limit: 16m\n  networks: {app: {}}\n  x-sfc: {node: " + srv1 + "}\n web:\n  image: " + image + "\n  cpus: 0.1\n  mem_limit: 16m\n  environment: {MODE: " + mode + "}\n  depends_on: [first]\n  networks: {app: {}}\n  x-sfc:\n   node: " + srv1 + "\n   secrets: {from: [group/shop-db], env: [{source: db, name: DB_PASSWORD}]}\nsecrets:\n db:\n  x-sfc: {key: DB_PASSWORD}\nnetworks:\n app: {external: true, name: lan}\n"
	}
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
	deploy(doc("one"))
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
	deploy(doc("two"))
	c.Wait("the original container is gone", func() bool { now := web(); return len(now) == 1 && now[0] != before[0] })
	close(done)
	if <-gap {
		t.Fatal("no web container ran during the change")
	}
	if env := c.Nodes[1].Engine.Env(web()[0]); !slices.Contains(env, "MODE=two") || !slices.Contains(env, "DB_PASSWORD=db-value-77aa") {
		t.Fatalf("new container env: %v", env)
	}
}
