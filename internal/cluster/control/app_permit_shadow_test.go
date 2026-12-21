// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// Under shadow, a borrower that writes into the shared decoded apps is
// caught on the next read of the same book.
func TestShadowCatchesBorrowedAppsWrite(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	useValidateMode(t, validateShadow)
	permitAppsDecoded.Store(nil)
	apps, err := f.p.readOnlyApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	key := appKey("tenant", "source-app")
	entry := apps.entries[key]
	other, _ := deployment.NewInventory(f.p.Cluster, "tenant", "source-app", "deploy")
	entry.Inventory = other
	apps.entries[key] = entry
	defer func() {
		permitAppsDecoded.Store(nil)
		if recover() == nil {
			t.Fatal("write into the shared apps not caught")
		}
	}()
	_, _ = f.p.readOnlyApps(f.s)
}
