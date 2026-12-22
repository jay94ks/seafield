// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// An adopted account's verifier is stored from its sealed export under this
// cluster's master key: only while the import key is open, only for an adopted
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
	for _, r := range m.Nodes[:2] {
		for !r.certificateNative().HasMaster() {
			if ctx.Err() != nil {
				t.Fatal("voter never received the master key")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	const ref = "vault/builtin/system/credentials/initial/old/aa@1"
	data, err := json.Marshal(access.UserAdoption{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: ref, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "users", OldID: "alice", OldRevision: 3, BundleID: "b1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	credData := []byte(`{"UserID":"alice","CredentialID":"pw","Method":"password"}`)

	query := func(public [32]byte, bundle, oldID string, material []byte, data []byte) api.AdoptCredentialQuery {
		item := exportbundle.Item{Kind: "user-credentials", OldID: oldID, Data: data}
		box, err := exportseal.Seal(public, exportbundle.AAD(item, bundle, public), material)
		if err != nil {
			t.Fatal(err)
		}
		return api.AdoptCredentialQuery{OldID: oldID, BundleID: bundle, Data: data, Sealed: box}
	}
	send := func(q api.AdoptCredentialQuery) (api.AdoptCredentialReply, error) {
		return m.client.AdoptCredential(ctx, m.Peer(0), m.session, q)
	}

	m.Change(0, "open-1", control.OpenImportKeyAction, 0, control.ImportKeyChange{})
	key, err := m.client.ImportKey(ctx, m.Peer(0), m.session)
	if err != nil || !key.Open {
		t.Fatal("import key did not open", err)
	}
	good := query(key.Public, "b1", ref, []byte("verifier-material"), credData)

	// The account is not adopted yet: refused, nothing stored.
	if _, err := send(good); err == nil {
		t.Fatal("a verifier of an account that is not adopted was stored")
	}
	m.Change(0, "adopt-alice", control.AdoptUserAction, 0, a)

	// Another bundle, another reference, another credential: refused.
	for name, q := range map[string]api.AdoptCredentialQuery{
		"another bundle":     func() api.AdoptCredentialQuery { q := good; q.BundleID = "b2"; return q }(),
		"another reference":  query(key.Public, "b1", "vault/builtin/system/credentials/initial/old/bb@1", []byte("x"), credData),
		"another credential": query(key.Public, "b1", ref, []byte("x"), []byte(`{"UserID":"alice","CredentialID":"other","Method":"password"}`)),
		"not a box":          {OldID: ref, BundleID: "b1", Data: credData, Sealed: []byte("plain")},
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

	// A retried import: same answer, nothing written.
	again, err := send(good)
	if err != nil || !again.Already {
		t.Fatalf("again: %+v %v", again, err)
	}
}
