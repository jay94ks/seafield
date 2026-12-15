// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

// Browsing a node's directories needs ManageCluster; a tenant scope with
// Read and ManageVolumes is not enough, and an unknown node has no owner.
func TestNodeDirsReadNeedsManageCluster(t *testing.T) {
	f := newBackupCore(t)
	if _, err := f.p.NodeDirsRead(f.s, f.session, 10, "node-a"); err != nil {
		t.Fatalf("administrator: %v", err)
	}
	if _, err := f.p.NodeDirsRead(f.s, f.session, 10, "node-missing"); err == nil {
		t.Fatal("a node that is not a member was resolved")
	}
	tenant := f.session
	tenant.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read, access.ManageVolumes}}}
	tenant.Signature = ed25519.Sign(f.node, access.SessionBytes(tenant))
	if _, err := f.p.NodeDirsRead(f.s, tenant, 10, "node-a"); !errors.Is(err, access.ErrDenied) {
		t.Fatalf("tenant scope: %v", err)
	}
}
