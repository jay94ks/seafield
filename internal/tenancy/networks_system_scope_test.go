// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

// The network package names the system network's isolation tenant itself
// (it cannot import tenancy); both must stay the same string.
func TestSystemScopeIsTheIsolationSystemTenant(t *testing.T) {
	if SystemScope != network.SystemIsolationTenant {
		t.Fatal(SystemScope, network.SystemIsolationTenant)
	}
}
