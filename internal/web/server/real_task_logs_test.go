// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// When sfcd cannot give a task's log page, the web answer names the reason
// and is never an empty page.
func TestRealServerTaskLogRefusalsNameTheReason(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[1].Engine.Publish(cfg, image)
	doc := "name: web\nservices:\n web:\n  image: " + image + "\n  cpus: 0.1\n  mem_limit: 16m\n  networks: {app: {ipv4_address: 10.199.0.10}}\n  x-sfc: {node: " + srv1 + "}\nnetworks:\n app: {external: true, name: lan}\n"
	code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": op(), "yaml": doc, "deployment": "prod"})
	if state := opState(t, code, out); state != "applied" {
		t.Fatalf("deploy: %s %d %v", state, code, out)
	}
	c.Wait("deploy succeeded", func() bool {
		_, out = f.do("GET", "/api/v1/t/shop/apps", nil)
		app := out["items"].([]any)[0].(map[string]any)
		return app["operation"].(map[string]any)["status"] == "Succeeded"
	})
	ids := c.Nodes[1].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
	if len(ids) != 1 {
		t.Fatalf("containers: %v", ids)
	}
	_, out = f.do("GET", "/api/v1/t/shop/apps/web/tasks", nil)
	task := out["items"].([]any)[0].(map[string]any)
	path := "/api/v1/t/shop/apps/web/task/logs?service=web&instance=" + task["instance"].(string)

	refused := func(query, reason string) {
		t.Helper()
		code, out := f.do("GET", path+query, nil)
		e, _ := out["error"].(map[string]any)
		if code != 422 || e["code"] != "invalid" || e["inputCode"] != reason || out["lines"] != nil {
			t.Fatalf("want %s: %d %.300s", reason, code, fmt.Sprint(out))
		}
	}
	// write adds n lines of size bytes and waits until sfcd has stored them.
	written := 0
	write := func(n, size int) {
		t.Helper()
		for range n {
			written++
			if err := c.Nodes[1].Engine.Log(ids[0], false, fmt.Sprintf("line-%06d %s", written, strings.Repeat("x", size))); err != nil {
				t.Fatal(err)
			}
		}
		last := fmt.Sprintf("line-%06d", written)
		c.Wait("lines stored up to "+last, func() bool {
			_, out := f.do("GET", path+"&limit=1", nil)
			return strings.Contains(fmt.Sprint(out["lines"]), last)
		})
	}

	refused("&cursor="+strings.Repeat("a", 64)+":1", "CURSOR_EXPIRED")

	// Each read of more than one page keeps a window for its cursor, up to
	// 16 on a server.
	write(100, 1000)
	for i := range 16 {
		if code, out := f.do("GET", path+"&limit=100", nil); code != 200 || out["cursor"] == nil {
			t.Fatalf("window %d: %d %.300s", i, code, fmt.Sprint(out))
		}
	}
	refused("&limit=100", "LOG_CURSOR_CAPACITY")

	// More than one window can hold (8 MiB).
	write(2200, 4<<10)
	refused("&limit=5000", "LOG_WINDOW_LIMIT")
}
