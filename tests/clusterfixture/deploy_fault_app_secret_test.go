// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// database is an app with one service that keeps its data in a volume and
// reads two secrets as files. route adds a line on the gateway of node 1,
// which the tenant runs tasks on.
func database(from string, route bool) func(shape) string {
	return func(s shape) string {
		d := "name: web\n"
		if route {
			d += "x-sfc:\n  ingress:\n  - node: \"" + prodIDs[1] + "\"\n    host: " + secondHost + "\n    service: shell\n    port: 8080\n    health: /readyz\n"
		}
		return d + `services:
  shell:
    image: ` + imageRef(s.Image) + `
    cpus: 0.1
    mem_limit: 16m
    environment: {POSTGRES_PASSWORD_FILE: /run/secrets/admin-password}
    secrets: [admin-password, backend-password]
    healthcheck: {test: [CMD, pg_isready], interval: 5s, timeout: 3s, retries: 5}
    volumes: ["pgdata:/var/lib/postgresql/data"]
    networks: {app: {aliases: [pg]}}
    x-sfc:
      node: "` + prodIDs[1] + `"
      ready: healthcheck
      secrets: {from: [` + from + `]}
networks:
  app: {external: true, name: lan}
volumes:
  pgdata:
    x-sfc: {node: "` + prodIDs[1] + `", uid: 70, gid: 70, mode: "0700"}
secrets:
  admin-password: {x-sfc: {key: POSTGRES_PASSWORD}}
  backend-password: {x-sfc: {key: BACKEND_PASSWORD}}
`
	}
}

// TestDeployWithoutGatewayOnlyLine deploys apps with secrets that have no line
// on a gateway outside the tenant's nodes: first, with a new image, after
// their secrets were asked for by name in the app's own scope and in the
// tenant's.
func TestDeployWithoutGatewayOnlyLine(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for _, c := range []struct {
		name, from string
		route      bool
	}{
		{"app-scope", "pg-init, app/pg-owner", false},
		{"tenant-scope-with-line", "tenant/pg-init, tenant/pg-owner", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
			defer cancel()
			p := newProd(t, ctx, Gateway(prodIDs[1]))
			if c.route {
				p.gatewayOnServer()
			}
			prefix, parent := "", "root"
			if !strings.HasPrefix(c.from, "tenant/") {
				prefix, parent = "a1--web--", "a1--web"
			}
			p.store(prefix+"pg-init", parent, "POSTGRES_PASSWORD")
			p.store(prefix+"pg-owner", parent, "BACKEND_PASSWORD")
			p.doc = database(c.from, c.route)
			for _, image := range []string{"a", "b"} {
				id := "deploy-" + image
				if got := p.deploy(id, shape{Image: image}, deployLimit); got != id+" Succeeded" {
					p.report()
					t.Fatal(got)
				}
				if !p.running("shell") || !p.runningOn(1, "shell") {
					p.report()
					t.Fatal("the container does not run after ", id)
				}
				if c.route {
					gateway, _, _ := net.SplitHostPort(p.c.Nodes[1].Config.Node.Listen)
					code, body := 0, ""
					for end := time.Now().Add(20 * time.Second); code != 200 && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
						code, body = getFrom(gateway, secondHost)
					}
					if code != 200 {
						t.Fatal("the line answers ", code, body)
					}
				}
			}
			p.restart("plain")
			if !p.running("shell") {
				t.Fatal("the container does not run after a restart")
			}
		})
	}
}
