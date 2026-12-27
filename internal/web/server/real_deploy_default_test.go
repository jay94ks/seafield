// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// The web screen deploys without a deployment (the app.yaml names none):
// the web takes the one sfcd's plan picked, as the CLI does, instead of
// sending an empty one (op result 2 at step 0 in the lab), and the app row
// shows health in lower case (healthy), as the screen reads it.
func TestRealServerDeployDefaultDeployment(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	image := "docker.io/library/busybox@sha256:" + strings.Repeat("b", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/bin/sh"}
	c.Nodes[1].Engine.Publish(cfg, image)
	doc := "name: box\nservices:\n box:\n  image: " + image + "\n  cpus: 0.1\n  mem_limit: 16m\n  networks: {app: {}}\n  x-sfc: {node: " + srv1 + "}\nnetworks:\n app: {external: true, name: lan}\n"
	code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": op(), "yaml": doc})
	if state := opState(t, code, out); state != "applied" {
		t.Fatalf("deploy: %s %d %v", state, code, out)
	}
	c.Wait("deploy succeeded", func() bool {
		_, out = f.do("GET", "/api/v1/t/shop/apps", nil)
		items, _ := out["items"].([]any)
		if len(items) != 1 {
			return false
		}
		app := items[0].(map[string]any)
		return app["deployment"] == "box" && app["operation"].(map[string]any)["status"] == "Succeeded" && app["health"] == "healthy"
	})
}
