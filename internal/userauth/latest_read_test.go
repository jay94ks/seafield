// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Engine.Read(ctx, true) answers only on the leader. A handler that may run on
// any other server reads through authenticationView.
func TestLatestReadsStayOnLeaderPaths(t *testing.T) {
	// The number of such reads in each file whose code runs on the leader: a
	// method the dispatcher forwards there, or a branch behind IsLeader.
	leader := map[string]int{
		"app_move_plan.go": 1, "container_observation.go": 1, "external_registry_probe.go": 1,
		"image_cache.go": 1, "image_resolve.go": 1, "ingress.go": 2, "network_dns_read.go": 1,
		"public_reads.go": 1, "registry_catalogue.go": 1, "registry_prune.go": 1, "registry_pulls.go": 1,
		"service.go": 1, "vault_storage_queries.go": 1, "volume_queries.go": 2,
	}
	latest := regexp.MustCompile(`Engine\.Read\([^()]*, true\)`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(latest.FindAll(source, -1)); n != leader[name] {
			t.Errorf("%s: %d latest reads, %d listed; a server that does not lead cannot make one (use authenticationView)", name, n, leader[name])
		}
	}
}
