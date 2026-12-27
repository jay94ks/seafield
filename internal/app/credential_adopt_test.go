// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// An adopted account's verifier is stored from its sealed export under a data
// key the voters hold: only while the import key is open, only for an adopted
// account that names the reference on that credential, only from a box that
// opens for its own item and bundle; again it is a no-op that says so.
func TestAdoptCredential(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedMembers(t, ctx, t.TempDir(), admin, 3, 2)
	const ref = "vault/builtin/system/credentials/initial/old/aa@1"
	data, err := json.Marshal(access.UserAdoption{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: ref, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "users", OldID: "alice", OldRevision: 3, BundleID: "b1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	credData := []byte(`{"UserID":"alice","CredentialID":"pw","Method":"password"}`)

	var epoch uint64
	query := func(public [32]byte, bundle, oldID string, material []byte, data []byte) api.AdoptCredentialQuery {
		item := exportbundle.Item{Kind: "user-credentials", OldID: oldID, Data: data}
		cluster, boxes := boxFor(t, m.Nodes[0], epoch, bundle, item, public, material)
		return api.AdoptCredentialQuery{OldID: oldID, BundleID: bundle, ImportCluster: cluster, ImportEpoch: epoch, Data: data, Boxes: boxes}
	}
	send := func(q api.AdoptCredentialQuery) (api.AdoptCredentialReply, error) {
		return m.client.AdoptCredential(ctx, m.Peer(0), m.session, q)
	}

	epoch = openImportWindow(t, ctx, m, "open-1")
	good := query(sealKeyOf(t, m.Nodes[0]), "b1", ref, []byte("verifier-material"), credData)

	// The account is not adopted yet: refused, nothing stored.
	if _, err := send(good); err == nil {
		t.Fatal("a verifier of an account that is not adopted was stored")
	}
	m.Change(0, "adopt-alice", control.AdoptUserAction, 0, a)

	// Another bundle, another reference, another credential: refused.
	for name, q := range map[string]api.AdoptCredentialQuery{
		"another bundle":     func() api.AdoptCredentialQuery { q := good; q.BundleID = "b2"; return q }(),
		"another reference":  query(sealKeyOf(t, m.Nodes[0]), "b1", "vault/builtin/system/credentials/initial/old/bb@1", []byte("x"), credData),
		"another credential": query(sealKeyOf(t, m.Nodes[0]), "b1", ref, []byte("x"), []byte(`{"UserID":"alice","CredentialID":"other","Method":"password"}`)),
		"not a box":          {OldID: ref, BundleID: "b1", Data: credData, ImportCluster: m.Nodes[0].controlPolicy.Cluster, ImportEpoch: epoch, Boxes: []exportbundle.Box{{Voter: m.Nodes[0].Identity.Public, Sealed: []byte("plain")}}},
	} {
		if _, err := send(q); err == nil {
			t.Fatalf("%s: stored", name)
		}
	}
	if _, found, _ := (builtinLedger{m.Nodes[0]}).Record(ctx, credentials.BuiltinID(ref)); found {
		t.Fatal("a refused item left a record")
	}

	reply, err := send(good)
	if err != nil || reply.Already {
		t.Fatalf("store: %+v %v", reply, err)
	}
	var rec credentials.BuiltinRecord
	m.wait("the record reaches the voter", func() bool {
		var found bool
		rec, found, _ = (builtinLedger{m.Nodes[1]}).Record(ctx, credentials.BuiltinID(ref))
		return found
	})
	if rec.User != "alice" || rec.Credential != "pw" || rec.Method != access.Password || rec.Reference != ref {
		t.Fatalf("record binding: %+v", rec)
	}
	// Both voters open it: one from its own box, the other with the data key it
	// holds too (the hand-over reached it before the record was written).
	for i, node := range m.Nodes[:2] {
		if i == 1 {
			// A voter that lost its box pulls the key from the other voter,
			// which answers because its own committed state lists the asker.
			if err := (nodeseal.BoltStore{DB: node.reports}).Delete(credentialKeyItem(rec.ID)); err != nil {
				t.Fatal(err)
			}
			// The same for the sealed payload: Raft holds only its digest.
			if err := (nodeseal.BoltStore{DB: node.reports}).Delete(payloadItem(credentialKeyItem(rec.ID), rec.Digest)); err != nil {
				t.Fatal(err)
			}
		}
		sealed, err := node.dataPayload(ctx, credentialKeyItem(rec.ID), rec.Digest)
		if err != nil {
			t.Fatalf("voter %d has no sealed payload for the record: %v", i, err)
		}
		rec.Sealed = sealed
		key, err := node.openDataKey(ctx, credentialKeyItem(rec.ID), rec.KeyID)
		if err != nil {
			t.Fatalf("voter %d has no data key for the record: %v", i, err)
		}
		got, err := credentials.OpenBuiltin(key, rec)
		if err != nil || string(got) != "verifier-material" {
			t.Fatal("the record does not open to the exported verifier with its data key", err)
		}
		clear(key)
		clear(got)
	}

	// A backup carries the record's data key and sealed payload, sealed to the
	// backup's recipient; a restore puts them into a new server's own stores, and
	// only for a record of the restored state that names this payload and key.
	{
		view, err := m.Nodes[0].physicalOwners()[0].currentView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		recipient, err := clusterbackup.NewRecipient()
		if err != nil {
			t.Fatal(err)
		}
		section, missing, err := m.Nodes[0].backupSecrets(ctx, view.State, recipient.Public(), "backup-9")
		if err != nil || len(missing) != 0 {
			t.Fatal("the credential was not collected", missing, err)
		}
		items, err := clusterbackup.DecodeSecrets(section)
		p := m.Nodes[0].controlPolicy
		rb := &RestoreBackup{Manifest: clusterbackup.Manifest{Cluster: p.Cluster, Admin: p.BootstrapKey, TrustRoot: p.TrustRoot, Genesis: p.Genesis, Operation: "backup-9"}, state: view.State, items: items}
		rb.recipient = recipient.Private()
		if err != nil || len(items) != 1 || items[0].Kind != credentialKeyKind || items[0].ID != credentialKeyItem(rec.ID).ID {
			t.Fatal("the section does not hold the credential's item", len(items), err)
		}
		target := m.Nodes[2]
		reports := nodeseal.BoltStore{DB: target.reports}
		_ = reports.Delete(credentialKeyItem(rec.ID))
		_ = reports.Delete(payloadItem(credentialKeyItem(rec.ID), rec.Digest))
		moved := items[0]
		moved.ID = "00" + moved.ID[2:]
		rb.items = []clusterbackup.SecretItem{moved}
		if counts, err := target.restoreSecretItems(rb); err != nil || len(counts) != 1 || counts[0].Kept != 0 || counts[0].Skipped != 1 {
			t.Fatal("an item that names no record was kept", counts, err)
		}
		rb.items = items
		if counts, err := target.restoreSecretItems(rb); err != nil || len(counts) != 1 || counts[0].Kind != credentialKeyKind || counts[0].Kept != 1 {
			t.Fatal("the credential item was not kept", counts, err)
		}
		key, err := target.openDataKey(ctx, credentialKeyItem(rec.ID), rec.KeyID)
		payload, ok := reports.Get(payloadItem(credentialKeyItem(rec.ID), rec.Digest))
		if err != nil || !ok {
			t.Fatal("the restored server does not hold the key and payload", err)
		}
		rec.Sealed = payload
		if got, err := credentials.OpenBuiltin(key, rec); err != nil || string(got) != "verifier-material" {
			t.Fatal("the restored credential does not open to the verifier", err)
		}
		clear(key)
		rb.Clear()
	}

	// Holder receipts: taking voter 1 away leaves voter 0 as the only candidate
	// (floor 1). Its receipt counts while it holds the record's key box and
	// sealed payload, and says so when the payload is gone.
	view, err := m.Nodes[0].physicalOwners()[0].currentView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	members, err := m.Nodes[0].controlPolicy.Members(view.State)
	if err != nil {
		t.Fatal(err)
	}
	var target string
	for _, e := range members.Entries {
		if k, err := identity.ParseKey(e.CurrentPeer().Key); err == nil && k == m.Nodes[1].Identity.Public {
			target = e.Peer.ID
		}
	}
	needs, err := m.Nodes[0].controlPolicy.HolderNeeds(view.State, members, target)
	if err != nil || len(needs) == 0 {
		t.Fatalf("needs %v %v", needs, err)
	}
	evidence := func() nodeseal.Report {
		t.Helper()
		ev, err := m.Nodes[0].holderEvidence(ctx, view, target)
		if err != nil || ev == nil {
			t.Fatalf("evidence %v %v", ev, err)
		}
		return nodeseal.Evaluate(m.Nodes[0].controlPolicy.Cluster, target, time.Now().Unix(), needs, ev.Receipts)
	}
	if rep := evidence(); !rep.Planned() || !rep.Forced() {
		t.Fatalf("a voter that holds everything: %+v", rep)
	}
	if err := (nodeseal.BoltStore{DB: m.Nodes[0].reports}).Delete(payloadItem(credentialKeyItem(rec.ID), rec.Digest)); err != nil {
		t.Fatal(err)
	}
	if rep := evidence(); rep.Planned() || rep.Forced() || rep.Lost["credential"] != 1 {
		t.Fatalf("a voter that lost the payload still counts: %+v", rep)
	}
	// The lost payload is pulled back from the other voter; the receipt counts again.
	if _, err := m.Nodes[0].dataPayload(ctx, credentialKeyItem(rec.ID), rec.Digest); err != nil {
		t.Fatal(err)
	}
	if rep := evidence(); !rep.Planned() {
		t.Fatalf("after the pull: %+v", rep)
	}

	// A retried import: same answer, nothing written.
	again, err := send(good)
	if err != nil || !again.Already {
		t.Fatalf("again: %+v %v", again, err)
	}
}

// adoptedFixtureCredential adopts a user and stores one exported verifier for it
// through the first node, and returns the record every voter then holds. The
// verifier material is "verifier-material".
func adoptedFixtureCredential(t *testing.T, ctx context.Context, m *managedVoters) credentials.BuiltinRecord {
	t.Helper()
	const ref = "vault/builtin/system/credentials/initial/old/zz@1"
	data, err := json.Marshal(access.UserAdoption{ID: "carol", Username: "carol", Enabled: true, Credentials: []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: ref, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "users", OldID: "carol", OldRevision: 3, BundleID: "b9", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	credData := []byte(`{"UserID":"carol","CredentialID":"pw","Method":"password"}`)
	// The certificate fixture before this one may have opened the window already.
	var epoch uint64
	if view, err := m.Nodes[0].physicalOwners()[0].currentView(ctx); err == nil {
		if k, err := m.Nodes[0].controlPolicy.ImportKey(view.State); err == nil && k.Open {
			epoch = k.Epoch
		}
	}
	if epoch == 0 {
		epoch = openImportWindow(t, ctx, m, "open-cred")
	}
	m.Change(0, "adopt-carol", control.AdoptUserAction, 0, a)
	item := exportbundle.Item{Kind: "user-credentials", OldID: ref, Data: credData}
	cluster, boxes := boxFor(t, m.Nodes[0], epoch, "b9", item, sealKeyOf(t, m.Nodes[0]), []byte("verifier-material"))
	q := api.AdoptCredentialQuery{OldID: ref, BundleID: "b9", ImportCluster: cluster, ImportEpoch: epoch, Data: credData, Boxes: boxes}
	if _, err = m.client.AdoptCredential(ctx, m.Peer(0), m.session, q); err != nil {
		t.Fatal("the verifier was not stored", err)
	}
	var rec credentials.BuiltinRecord
	m.wait("the credential record reaches the voters", func() bool {
		var found bool
		rec, found, _ = (builtinLedger{m.Nodes[0]}).Record(ctx, credentials.BuiltinID(ref))
		if !found {
			return false
		}
		_, found, _ = (builtinLedger{m.Nodes[1]}).Record(ctx, credentials.BuiltinID(ref))
		return found
	})
	return rec
}
