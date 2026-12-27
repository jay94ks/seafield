// SPDX-License-Identifier: Apache-2.0

package access

import (
	"errors"
	"testing"
)

func TestRecreateTenantStartsEmptyAndShutsOutTheOldOne(t *testing.T) {
	c, err := New([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.Enroll([32]byte{1}, User{ID: "admin", Username: "admin", Enabled: true, SystemAdmin: true, Credentials: []Credential{{ID: "key", Method: PrivateKey, PublicKey: [32]byte{1}, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.CreateTenant("admin", "gone", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecreateTenant("admin", "gone", 0, 50); !errors.Is(err, ErrConflict) {
		t.Fatal("a living tenant was replaced", err)
	}
	// The retired row, and a file grant the old life left.
	row := c.tenants["gone"]
	row.Phase, row.Enabled = TenantDeleted, false
	c.tenants["gone"] = row
	c.volumeFiles = []VolumeFileFolderGrant{{Tenant: "gone"}, {Tenant: "other"}}

	n, err := c.RecreateTenant("admin", "gone", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := n.Tenant("gone")
	if got.Phase != TenantActive || got.Since != 50 || got.Revision != n.revision || n.revision != c.revision+1 || len(n.volumeFiles) != 1 || n.volumeFiles[0].Tenant != "other" {
		t.Fatal(got, n.volumeFiles, n.revision, c.revision)
	}
	if len(c.volumeFiles) != 2 {
		t.Fatal("the old catalog changed")
	}

	named := Session{User: "admin", IssuedAt: 40, Scopes: []Scope{{Tenant: "gone", Actions: []Action{ManageMembers}}}}
	all := Session{User: "admin", IssuedAt: 40, Scopes: []Scope{{Tenant: "*", Actions: []Action{ManageMembers}}}}
	var early SignedBeforeTenantError
	if err := n.authorizeScope(all, 49, "gone", ManageMembers, "", false); !errors.As(err, &early) || early.Seconds != 1 || !errors.Is(err, ErrDenied) {
		t.Fatal("a request signed before the create", err)
	}
	if err := n.authorizeScope(all, 50, "gone", ManageMembers, "", false); err != nil {
		t.Fatal("the same second", err)
	}
	if err := n.authorizeScope(named, 60, "gone", ManageMembers, "", false); !errors.Is(err, ErrDenied) {
		t.Fatal("an older session's tenant scope", err)
	}
	named.IssuedAt = 50
	if err := n.authorizeScope(named, 60, "gone", ManageMembers, "", false); err != nil {
		t.Fatal(err)
	}
}
