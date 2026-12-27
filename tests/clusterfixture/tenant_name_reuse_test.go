// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/app"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/userauth"
)

// TestReusedTenantNameSecretWithOneVoterAway deletes a tenant, creates the
// name again and writes the secret of the same name while one of three voters
// is stopped. Once that voter is back it holds the new value and no longer the
// earlier tenant's.
func TestReusedTenantNameSecretWithOneVoterAway(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the builtin vault upkeep")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	c := New(t, ctx, 3)
	client, session := c.AdminSession()

	const tenant, object = "reused", "db"
	tree := func() (control.Vault, uint64) {
		t.Helper()
		v, err := c.Policy.Vault(c.State())
		if err != nil {
			t.Fatal(err)
		}
		found, ok := v.Trees[tenant]
		if !ok {
			t.Fatal("no vault tree")
		}
		return v, found.Revision()
	}
	write := func(id, value string) [32]byte {
		t.Helper()
		c.Change(0, "init-"+id, "vault-init", 0, control.VaultRealm{Realm: tenant, Root: "root"})
		_, rev := tree()
		c.Change(0, "create-"+id, "vault-create", rev, control.VaultObject{Realm: tenant, Object: secrets.Object{ID: object, Parent: "root", Kind: secrets.Secret, Reference: secrets.Reference{Keys: []string{"key"}}}})
		plan, err := client.PlanVaultWrite(ctx, c.Peer(0), session, control.VaultWritePlanRequest{Realm: tenant, ID: id, Object: object, Kind: secrets.ValueWrite, Keys: []string{"key"}})
		if err != nil {
			t.Fatal("plan", id, err)
		}
		c.Change(0, "prepare-"+id, "vault-prepare-write", plan.TreeRevision, control.VaultWrite{Realm: tenant, Request: plan.Request})
		_, rev = tree()
		c.Change(0, "dispatch-"+id, "vault-dispatch-write", rev, control.VaultWriteAction{Realm: tenant, ID: id, Epoch: plan.Request.Epoch})
		reply, err := client.WriteVault(ctx, c.Peer(0), session, userauth.SecretRequest{Realm: tenant, ID: id, Mode: "execute", Values: map[string][]byte{"key": []byte(value)}})
		if err != nil || reply.VaultObservation == nil {
			t.Fatal("write", id, reply.Code, err)
		}
		_, rev = tree()
		c.Change(0, "observe-"+id, "vault-observe-write", rev, control.VaultObserve{Observation: *reply.VaultObservation})
		v, rev := tree()
		pending, _ := v.Trees[tenant].Write(id)
		c.Change(0, "publish-"+id, "vault-publish-write", rev, control.VaultWriteAction{Realm: tenant, ID: id, Epoch: pending.Request.Epoch, ObjectRevision: pending.ExpectedObjectRevision})
		return reply.VaultObservation.Digest
	}
	holders := func() int {
		v, _ := tree()
		h, _ := v.Trees[tenant].BuiltinHolding(secrets.ValueWrite, object, 1)
		return len(h.Holders)
	}
	tenantRevision := func() uint64 {
		t.Helper()
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		found, ok := catalog.Tenant(tenant)
		if !ok {
			t.Fatal("no tenant")
		}
		return found.Revision
	}

	c.Change(0, "tenant-old", "create-tenant", 0, control.TenantID{ID: tenant})
	old := write("old", "old-value")
	c.Wait("every voter holds the first value", func() bool { return holders() == 3 })

	away := c.Nodes[2]
	if err := away.Runtime.Close(); err != nil {
		t.Fatal("stop", err)
	}
	away.Runtime = nil

	selection := control.TenantRetirementSelection{Tenant: tenant, Operation: "retire-reused"}
	c.Change(0, "retire-begin", "begin-tenant-retirement", tenantRevision(), selection)
	revisionOfSecret := func() uint64 {
		v, _ := tree()
		found, _ := v.Trees[tenant].Object(object)
		return found.Revision
	}
	c.Change(0, "revoke-secret", "vault-revoke", revisionOfSecret(), control.VaultSelection{Realm: tenant, ID: object})
	c.Change(0, "retire-secret", "vault-retire", revisionOfSecret(), control.VaultSelection{Realm: tenant, ID: object})
	// The nodes that owned something of the tenant report it closed.
	c.Wait("nodes report the tenant closed", func() bool {
		status, err := client.TenantRetirement(ctx, c.Peer(0), session, tenant, "")
		return err == nil && status.RemainingCount == 0 && status.Next == "" && status.ClosedOwners == status.OwnerCount
	})
	c.Change(0, "retire-finish", "finish-tenant-retirement", tenantRevision(), selection)

	c.Change(0, "tenant-new", "create-tenant", 0, control.TenantID{ID: tenant})
	fresh := write("new", "new-value")
	if fresh == old {
		t.Fatal("the second value has the first one's digest")
	}
	if got := holders(); got != 2 {
		t.Fatal("holders with one voter away", got)
	}

	var err error
	if away.Runtime, err = app.Open(away.Config); err != nil {
		t.Fatal("start again", err)
	}
	c.serve(away)
	c.Wait("the returned voter holds the new value", func() bool { return holders() == 3 })
	// Unread values go with an upkeep run, at most 30 seconds apart.
	time.Sleep(65 * time.Second)

	for _, n := range c.Nodes {
		if err := n.Runtime.Close(); err != nil {
			t.Fatal("close", n.ID, err)
		}
		n.Runtime = nil
		store, err := secrets.OpenBuiltinStore(filepath.Join(n.Config.Node.StateDir, "vault", "builtin.db"), secrets.BuiltinStoreLimit)
		if err != nil {
			t.Fatal("open store", n.ID, err)
		}
		if !store.Has(fresh) {
			t.Error(n.ID, "lacks the new value")
		}
		if store.Has(old) {
			t.Error(n.ID, "still holds the earlier tenant's value")
		}
		_ = store.Close()
	}
}
