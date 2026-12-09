// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A tenant with no limit on a node shares the node-wide one: its first
// network needs no 'tenant quota set'. When the shared network count is
// used up, the refusal says so instead of "the record changed".
func TestTenantWithoutQuotaSharesNodeLimit(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "tenant", "create", "shop", "--nodes", "node-a")
	f.run(0, "tenant", "create", "db", "--nodes", "node-a")
	f.run(0, "node", "quota", "set", "node-a", "--cpu", "4", "--memory", "8GiB", "--networks", "1", "--consumers", "16")
	file := filepath.Join(f.home, "network.yaml")
	if err := os.WriteFile(file, []byte(testNetwork), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run(0, "--tenant", "shop", "network", "create", "-f", file)
	other := strings.NewReplacer("shop-net", "db-net", "10.240.10.", "10.240.30.", "shop.sfc.test", "db.sfc.test").Replace(testNetwork)
	if err := os.WriteFile(file, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	out, diagnostic := f.runBoth(1, "--tenant", "db", "network", "create", "-f", file)
	if !strings.Contains(out+diagnostic, "network limit") || strings.Contains(out+diagnostic, "record changed") {
		t.Fatal(out, diagnostic)
	}
}
