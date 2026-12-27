// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// openImportWindow opens the cluster to an import through the first node and
// waits until that node's committed view shows the window; it returns the epoch.
func openImportWindow(t *testing.T, ctx context.Context, m *managedVoters, id string) uint64 {
	t.Helper()
	m.Change(0, id, control.OpenImportKeyAction, 0, control.ImportKeyChange{})
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if view, err := m.Nodes[0].physicalOwners()[0].currentView(ctx); err == nil {
			if k, err := m.Nodes[0].controlPolicy.ImportKey(view.State); err == nil && k.Open {
				return k.Epoch
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the import window did not open")
		}
	}
}
