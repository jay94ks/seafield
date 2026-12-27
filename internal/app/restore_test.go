// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/vps"
)

// Every voter is lost. A new server restores the cluster backup: it is the
// only voter of the same cluster, the old members are retired by the
// restore, the backed-up state and the secret items are there (no
// cluster-wide key exists), the administrator logs in again with the same key, and the cluster grows the usual way.
func TestRestoreClusterFromBackupOnNewServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedVoters(t, ctx, t.TempDir(), admin, 2)
	m.Change(0, "before", "create-tenant", 0, control.TenantID{ID: "before"})
	// A certificate that cannot be issued again: its body travels in the backup.
	certRecord, oldID, der := adoptedFixtureCertificate(t, ctx, m)
	// And a credential verifier: the backup carries its data key and sealed
	// payload as a secret item; this server never held a key of the old voters.
	credRecord := adoptedFixtureCredential(t, ctx, m)
	// And a provider account key: a VPS vendor token sealed by a voter, whose
	// data key and payload the backup carries as a provider-key item.
	sealedProvider, err := m.client.SealProviderCredential(ctx, m.Peer(0), m.session, userauth.ProviderCredentialInput{Request: "provider-1", Account: "hs", Vendor: "hostinger", AccessKey: []byte("TOKEN-1234")})
	if err != nil {
		t.Fatal("the provider key was not sealed", err)
	}
	m.Change(0, "provider-1", control.PutProviderAccountAction, 0, control.ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{control.ProviderDNS}, Credential: &sealedProvider})
	// And a secret value of the builtin vault, written through the writer.
	writeBuiltinSecret(t, ctx, m, "before", "data", []byte("restored-secret-value"))
	key, _ := clusterbackup.KeyFromFile(bytes.Repeat([]byte{5}, 32))
	recipient, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	m.Change(0, "backup-1", "cluster-backup", 0, control.ClusterBackupChange{Operation: "backup-1", Recipient: recipient.Public()})
	file, err := backupFile(t, ctx, m, 0, "backup-1", recipient, key)
	if err != nil {
		t.Fatal(err)
	}
	m.Change(0, "later", "create-tenant", 0, control.TenantID{ID: "later"})
	for i := range m.Nodes {
		if err = m.Nodes[i].Close(); err != nil {
			t.Fatal(err)
		}
		m.Nodes[i] = nil
	}

	b, err := ReadRestoreBackup(bytes.NewReader(file), key)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Clear()
	if !slices.Equal(b.Lost, []string{"node-0", "node-1"}) || b.Generation != 1 {
		t.Fatal("backup", b.Lost, b.Generation)
	}
	if _, err = ReadRestoreBackup(bytes.NewReader(file[:len(file)-1]), key); err == nil {
		t.Fatal("cut backup read")
	}
	old := slices.Clone(m.Configs)
	// The new server takes over the old genesis' address: a retired
	// server's endpoint is free.
	fresh := m.nodeConfig("node-9")
	fresh.Node.Listen = old[0].Node.Listen
	// Keep the plan and snapshot as the command writes them, to play back
	// a start that stopped after storing the restored Raft snapshot.
	record, err := bootstrap.PrepareRestore(fresh, bootstrap.Policy{Cluster: b.Manifest.Cluster, Admin: b.Manifest.Admin, TrustRoot: b.Manifest.TrustRoot, Genesis: b.Manifest.Genesis, Version: b.Manifest.Version}, "restore-1")
	if err != nil {
		t.Fatal(err)
	}
	if err = planRestore(fresh, record, b, "restore-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	controlDir := filepath.Join(fresh.Node.StateDir, "control")
	kept := map[string][]byte{}
	for _, name := range []string{"restore-plan.json", "restore-snapshot.mds1"} {
		if kept[name], err = os.ReadFile(filepath.Join(controlDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := Restore(ctx, fresh, b, "restore-1", time.Now())
	if err != nil {
		t.Fatal("restore", err)
	}
	if restored.Installation.Root.Intent != lifecycle.RestoreIntent || restored.Installation.Root.Cluster != m.Cluster || !restored.Installation.Root.Installed.Standalone("node-9") {
		t.Fatal("installation", restored.Installation)
	}
	if cluster.RestorePending(fresh.Node.StateDir) {
		t.Fatal("restore plan kept")
	}
	for name, raw := range kept {
		if err = os.WriteFile(filepath.Join(controlDir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The stop being modelled came right after the restored snapshot. Restore
	// above also ran the restored node, and a clean stop snapshots the entries
	// it committed (Engine.Close): drop those newer snapshots, or the plan
	// rightly finds Raft state past its own and refuses ("Raft state already
	// exists", a flake whenever the node committed before it stopped).
	keepOnlyFirstSnapshot(t, filepath.Join(controlDir, "snapshots"))
	// A repeated command finds the restore done, and finishes one that
	// stopped after the restored snapshot.
	if _, err = Restore(ctx, fresh, b, "restore-1", time.Now()); err != nil || cluster.RestorePending(fresh.Node.StateDir) {
		t.Fatal("repeated restore", err)
	}

	node, err := Open(fresh)
	if err != nil {
		t.Fatal("start after restore", err)
	}
	// The sealed body is back in the new server's live store, and its key
	// comes from the secret item the backup carried, kept as a box of this
	// server's own: a node that wrote none of it.
	if held, err := node.certLive().Get(certRecord.ID); err != nil || held.Version != 1 || held.Certificate.Metadata.ID != oldID {
		t.Fatalf("the certificate body did not come back: %+v %v", held, err)
	} else if opened, err := certstore.OpenMaterial(held.Certificate, mustVoterKey(t, node, oldID)); err != nil {
		t.Fatal("the restored body does not open with its restored key", err)
	} else {
		if block, _ := pem.Decode(opened.Chain); block == nil || !bytes.Equal(block.Bytes, der) {
			t.Fatal("the restored chain is not the adopted one")
		}
		opened.Clear()
	}
	m.Nodes[0], m.Configs[0] = node, fresh
	self := config.Peer{ID: "node-9", Key: node.Identity.Actor(), Endpoint: fresh.Node.Listen, Voter: true}
	m.addPeer(self)
	m.Peers[0] = self
	m.Peers = m.Peers[:2]
	m.client.Peers = []sfcp.Peer{m.Peer(0)}
	m.wait("restored server leads", func() bool {
		_, err := node.Engine().Read(ctx, true)
		return err == nil
	})
	if m.session, err = m.client.Login(ctx, m.Peer(0), "admin", admin.Private); err != nil {
		t.Fatal("admin login after restore", err)
	}
	m.Change(0, "after", "create-tenant", 0, control.TenantID{ID: "after"})

	d := m.directory(node)
	topology, err := d.Topology()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"node-0", "node-1"} {
		n, ok := topology.Node(id)
		if !ok || n.Phase != lifecycle.Retired || n.Restored != 1 || !d.Gone(id) {
			t.Fatal("old member not retired", id, n)
		}
	}
	if c := topology.Configuration(); len(c.Members) != 1 || c.Members[0].ID != "node-9" || topology.Generation() != 1 || !d.Restored("restore-1") {
		t.Fatal("restored configuration", c)
	}
	// The credential's data key and payload are this server's own too, and open
	// the verifier the old cluster's voters held.
	credKey, err := node.openDataKey(ctx, credentialKeyItem(credRecord.ID), credRecord.KeyID)
	if err != nil {
		t.Fatal("the restored server holds no credential key", err)
	}
	credRecord.Sealed, err = node.dataPayload(ctx, credentialKeyItem(credRecord.ID), credRecord.Digest)
	if err != nil {
		t.Fatal("the restored server holds no credential payload", err)
	}
	if got, err := credentials.OpenBuiltin(credKey, credRecord); err != nil || string(got) != "verifier-material" {
		t.Fatal("the restored credential does not open to its verifier", err)
	}
	clear(credKey)
	// The secret value reads on this server, which did not write it.
	if got := readBuiltinSecret(t, ctx, node, "before", "data"); string(got) != "restored-secret-value" {
		t.Fatalf("the restored secret reads %q", got)
	}
	// The provider key opens the same way, on a server that never sealed it.
	provKey, err := node.openDataKey(ctx, providerKeyItem(sealedProvider.KeyID), sealedProvider.KeyID)
	if err != nil {
		t.Fatal("the restored server holds no provider key", err)
	}
	sealedProvider.Box, err = node.dataPayload(ctx, providerKeyItem(sealedProvider.KeyID), sealedProvider.Digest)
	if err != nil {
		t.Fatal("the restored server holds no provider payload", err)
	}
	if got, err := vps.Open(sealedProvider, provKey); err != nil || got.AccessKey != "TOKEN-1234" {
		t.Fatal("the restored provider key does not open its credential", err)
	}
	clear(provKey)
	view, err := node.Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := m.Policy.Catalog(view.State)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"before": true, "later": false, "after": true} {
		if _, ok := catalog.Tenant(id); ok != want {
			t.Fatal("tenant after restore", id, ok)
		}
	}

	// A lost voter comes back with its old state: it is refused and cannot
	// win an election alone, so writes keep working.
	back, err := Open(old[1])
	if err == nil {
		defer back.Close()
	}
	time.Sleep(3 * time.Second)
	m.Change(0, "with-old-back", "create-tenant", 0, control.TenantID{ID: "with-old-back"})

	// The cluster grows the usual way.
	m.AddMember("node-10", true)
	m.Change(0, "grown", "create-tenant", 0, control.TenantID{ID: "grown"})
}

// keepOnlyFirstSnapshot removes every Raft snapshot in dir but the one with
// the lowest index (directory names are term-index-milliseconds).
func keepOnlyFirstSnapshot(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, lowest := "", uint64(0)
	for _, entry := range entries {
		parts := strings.Split(entry.Name(), "-")
		if !entry.IsDir() || len(parts) != 3 {
			continue
		}
		index, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			continue
		}
		if first == "" || index < lowest {
			first, lowest = entry.Name(), index
		}
	}
	if first == "" {
		t.Fatal("no restored snapshot")
	}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != first && strings.Count(entry.Name(), "-") == 2 {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// writeBuiltinSecret creates the tree of tenant with one builtin secret and
// writes value to its key "key", in the steps the CLI takes.
func writeBuiltinSecret(t *testing.T, ctx context.Context, m *managedVoters, tenant, name string, value []byte) {
	t.Helper()
	tree := func() (secrets.Tree, bool) {
		view, err := m.Nodes[0].currentView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v, err := m.Nodes[0].controlPolicy.Vault(view.State)
		if err != nil {
			t.Fatal(err)
		}
		out, ok := v.Trees[tenant]
		return out, ok
	}
	m.Change(0, "vault-init", "vault-init", 0, control.VaultRealm{Realm: tenant, Root: "root"})
	current, _ := tree()
	m.Change(0, "vault-create", "vault-create", current.Revision(), control.VaultObject{Realm: tenant, Object: secrets.Object{ID: name, Parent: "root", Kind: secrets.Secret, Reference: secrets.Reference{Profile: secrets.BuiltinProfile, Keys: []string{"key"}}}})
	q := control.VaultWritePlanRequest{Realm: tenant, ID: "write-1", Object: name, Kind: secrets.ValueWrite}
	plan := func() control.VaultWritePlan {
		p, err := m.client.PlanVaultWrite(ctx, m.Peer(0), m.session, q)
		if err != nil {
			t.Fatal("plan the write", err)
		}
		return p
	}
	first := plan()
	m.Change(0, "vault-prepare", "vault-prepare-write", first.TreeRevision, control.VaultWrite{Realm: tenant, Request: first.Request})
	q = control.VaultWritePlanRequest{Realm: tenant, ID: "write-1"}
	m.Change(0, "vault-dispatch", "vault-dispatch-write", plan().TreeRevision, control.VaultWriteAction{Realm: tenant, ID: "write-1", Epoch: first.Request.Epoch})
	reply, err := m.client.WriteVault(ctx, m.Peer(0), m.session, userauth.SecretRequest{Realm: tenant, ID: "write-1", Mode: "execute", Values: map[string][]byte{"key": value}})
	if err != nil || reply.VaultObservation == nil || reply.VaultObservation.Outcome != reconcile.EffectApplied {
		t.Fatal("the writer did not store the value", err, reply.Code, reply.VaultObservation)
	}
	m.Change(0, "vault-observe", "vault-observe-write", plan().TreeRevision, control.VaultObserve{Observation: *reply.VaultObservation})
	stored := plan()
	m.Change(0, "vault-publish", "vault-publish-write", stored.TreeRevision, control.VaultWriteAction{Realm: tenant, ID: "write-1", Epoch: first.Request.Epoch, ObjectRevision: stored.Write.ExpectedObjectRevision})
}

// readBuiltinSecret opens the published revision of a builtin secret from
// node's own store, as an app input read does.
func readBuiltinSecret(t *testing.T, ctx context.Context, node *Runtime, tenant, name string) []byte {
	t.Helper()
	view, err := node.currentView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := node.controlPolicy.Vault(view.State)
	if err != nil {
		t.Fatal(err)
	}
	tree := vault.Trees[tenant]
	object, ok := tree.Object(name)
	if !ok {
		t.Fatal("no secret " + name)
	}
	holding, ok := tree.BuiltinHolding(secrets.ValueWrite, object.Reference.Object, object.Reference.Revision)
	if !ok {
		t.Fatal("no holding of " + name)
	}
	node.life.RLock()
	defer node.life.RUnlock()
	got, err := node.openBuiltinLeaf(control.AppInputFetchPermit{Realm: tenant, Builtin: &holding, Leaf: secrets.Leaf{Secret: name, Reference: object.Reference}})
	if err != nil {
		t.Fatal("the restored server cannot read the value", err)
	}
	return got.Values["key"]
}
