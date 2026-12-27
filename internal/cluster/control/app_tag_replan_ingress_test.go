// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func taggedRoutesDocument(withIngress bool) []byte {
	route := func(path, service string) string {
		return fmt.Sprintf("  - node: node-b\n    host: gw.example.test\n    path: %s\n    service: %s\n    port: 8080\n    gateway: external\n", path, service)
	}
	service := func(name string) string {
		return fmt.Sprintf("  %s:\n    image: docker.io/library/php:8.3\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {}}\n    x-sfc: {node: node-a}\n", name)
	}
	doc := "name: gw\nservices:\n" + service("web") + service("api") + "networks:\n  lan: {external: true, name: plain}\n"
	if withIngress {
		doc += "x-sfc:\n  ingress:\n" + route("/", "web") + route("/api", "api")
	}
	return []byte(doc)
}

// A deploy that adds a listener and names a moved tag is planned again by the
// resolve-images report, and the listener's service list stays out of its
// native.
func TestTagReplanKeepsTheListenerNative(t *testing.T) {
	f, keys := newClusterNodes(t, 2)
	features, opts := productionFeatures(t, f)
	tunNetwork(t, f, "plain", clusterNodeNames(2))
	setNodeGateways(t, f, "node-b", keys["node-b"])
	run := newAppRun(t, f, keys, "gw")
	run.routeSet = true
	run.running = "docker.io/library/php@sha256:" + fmt.Sprintf("%064x", 1)
	run.begin(taggedRoutesDocument(false), features, opts)
	if !run.drive() {
		t.Fatal("first deploy:", run.stuck)
	}
	run.finish()

	run.tagBase = 1
	phase, result := run.replace(taggedRoutesDocument(true), false, features, opts)
	if result.Code != state.Applied {
		t.Fatal("redeploy refused:", phase, result)
	}
	run.resolveImages()
	_, e := run.execution()
	if len(e.TagMoves()) == 0 {
		t.Fatal("the deploy was not planned again for its moved tag")
	}
	apps, _ := run.execution()
	inventory, _ := apps.Inventory("tenant", "gw")
	raw, err := inventory.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Active struct {
			ServiceSets []string
			TagMoved    []deployment.TagMove
		}
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Active.TagMoved) == 0 || !slices.Contains(stored.Active.ServiceSets, "ingress/app/tenant/gw/http") {
		t.Fatalf("moves %+v, listeners keeping their native %v", stored.Active.TagMoved, stored.Active.ServiceSets)
	}
}
