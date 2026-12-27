// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// The database the API depends on: one copy on node-b, no ingress.
const dbApp = `name: db
services:
  db:
    image: ` + webImage + `
    command: [/web]
    cpus: 0.1
    mem_limit: 16m
    networks: {app: {ipv4_address: 10.199.2.20}}
    x-sfc: {node: node-b, ready: {http: /readyz, port: 8080}}
networks:
  app: {external: true, name: lan}
`

// The API: two copies on two servers behind one route.
const apiApp = `name: api
x-sfc:
  ingress:
  - {node: edge, host: api.shop.test, service: api, port: 8080, health: /readyz}
services:
  api:
    image: ` + webImage + `
    command: [/web]
    cpus: 0.1
    mem_limit: 16m
    networks: {app: {}}
    x-sfc: {nodes: [node-a, node-b], ready: {http: /readyz, port: 8080}}
networks:
  app: {external: true, name: lan}
`

// dbAnswers asks the database at its own address, from inside its container's
// network.
func dbAnswers(n *Server) error {
	for _, ref := range runningOf(n, "db", "db") {
		return askDB(n.Engine.Namespace(ref))
	}
	return errors.New("no database container runs")
}

func askDB(namespace string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "nsenter", "--net="+namespace, "curl", "-s", "-f", "-m", "1", "http://10.199.2.20:8080/").Run()
}

// runningOf is the running containers of one service on one server. The key
// of a service with copies goes on with the server and the copy.
func runningOf(n *Server, app, service string) []string {
	running := map[string]bool{}
	for _, ref := range n.Engine.Running() {
		running[ref] = true
	}
	key := "workload/task/shop/" + app + "/" + service
	var out []string
	for _, ref := range n.Engine.Containers(nil) {
		if k := n.Engine.Labels(ref)["org.sfc.key"]; running[ref] && (k == key || strings.HasPrefix(k, key+"/")) {
			out = append(out, ref)
		}
	}
	return out
}

// serveApps makes every seeded service answer in whatever containers of either
// cluster run, until the test ends. The API answers only while its container
// reaches the database.
func serveApps(t *testing.T, s *Servers) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var done sync.WaitGroup
	var stops []func()
	served := map[string]bool{}
	done.Go(func() {
		for ; ctx.Err() == nil; time.Sleep(100 * time.Millisecond) {
			for _, n := range s.All {
				for _, app := range []string{"web", "api", "db"} {
					service := app
					for _, ref := range runningOf(n, app, service) {
						namespace := n.Engine.Namespace(ref)
						if served[ref+namespace] {
							continue
						}
						stop, err := n.Engine.Serve(ref, ":8080", appHandler(app, namespace))
						if err != nil {
							continue
						}
						served[ref+namespace] = true
						stops = append(stops, stop)
					}
				}
			}
		}
	})
	t.Cleanup(func() {
		cancel()
		done.Wait()
		for _, stop := range stops {
			stop()
		}
	})
}

func appHandler(app, namespace string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			return
		}
		if app == "api" {
			if err := askDB(namespace); err != nil {
				http.Error(w, "the database does not answer", http.StatusBadGateway)
				return
			}
		}
		_, _ = w.Write([]byte("hello from web"))
	})
}
