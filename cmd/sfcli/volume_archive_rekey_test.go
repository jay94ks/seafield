// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/volumearchive"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

type rekeyFixture struct {
	admin clusterbackup.Recipient
	b     control.VolumeArchiveBinding
	m     volumearchive.Manifest
	key   []byte
	boxes []clusterbackup.SealedMaster
	node  *nodeseal.Key
	id    ed25519.PrivateKey // the owner node's identity key that packed the archive
}

func publicOf(k ed25519.PrivateKey) [32]byte { return [32]byte(k.Public().(ed25519.PublicKey)) }

func newRekeyFixture(t *testing.T, scope volumes.Scope, id string, schema uint8, admin clusterbackup.Recipient) rekeyFixture {
	t.Helper()
	_, idKey, _ := ed25519.GenerateKey(rand.Reader)
	b := control.VolumeArchiveBinding{Schema: 1, ID: id, Scope: scope, Admin: admin.Public()}
	b.Source.Owner = volumes.Owner{Node: "node-a", Key: publicOf(idKey)}
	m := volumearchive.Manifest{Schema: schema, ID: id, Scope: scope}
	if schema == 2 {
		m.Binding = b.Digest()
	}
	var out bytes.Buffer
	w, key, err := clusterbackup.WriteSealedKey(&out, [][32]byte{admin.Public()}, clusterbackup.SealedTo{Cluster: scope.Cluster, Context: m.ContextOf()})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("data"))
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	boxes, err := clusterbackup.SealedKeys(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	node, err := nodeseal.NewKey(bytes.Repeat([]byte{6}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return rekeyFixture{admin: admin, b: b, m: m, key: key, boxes: boxes, node: node, id: idKey}
}

// statement is what the owner node signs: its seal key for this archive.
func (f rekeyFixture) statement(signer ed25519.PrivateKey, seal [32]byte) control.ArchiveSealStatement {
	st := control.ArchiveSealStatement{Schema: 1, Cluster: f.b.Scope.Cluster, Binding: f.b.Digest(), Seal: seal, Signer: publicOf(signer)}
	st.Signature = ed25519.Sign(signer, control.ArchiveSealStatementBytes(st))
	return st
}

func (f rekeyFixture) reply() api.VolumeArchiveKeyReply {
	return api.VolumeArchiveKeyReply{Archive: control.VolumeArchive{Phase: "Restoring", Binding: f.b, Manifest: &f.m}, SealKey: f.node.Public(), Seal: f.statement(f.id, f.node.Public()), Boxes: f.boxes}
}

// rotate gives the owner node a new identity key through one valid transition
// and returns it with the rows the leader would add.
func (f rekeyFixture) rotate(t *testing.T) (ed25519.PrivateKey, []lifecycle.IdentityTransition) {
	t.Helper()
	_, next, _ := ed25519.GenerateKey(rand.Reader)
	proof := lifecycle.IdentityProof{Schema: 1, Cluster: f.b.Scope.Cluster, Node: f.b.Source.Owner.Node, Operation: "rotation-one", Old: publicOf(f.id), New: publicOf(next), Prepared: [32]byte{1}}
	raw := lifecycle.IdentityProofBytes(proof)
	proof.OldSignature, proof.NewSignature = ed25519.Sign(f.id, raw), ed25519.Sign(next, raw)
	return next, []lifecycle.IdentityTransition{{Proof: proof, Index: 1, Revision: 1}}
}

func rekeyAdmin(t *testing.T) clusterbackup.Recipient {
	t.Helper()
	r, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The tool seals the data key to the owner's seal key under the committed
// row's binding: only that node opens it, and only for that archive.
func TestRekeySealsTheKeyToTheOwnerOnly(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	admin := rekeyAdmin(t)
	f := newRekeyFixture(t, scope, "daily", 2, admin)
	box, _, err := sealArchiveKey(f.reply(), api.VolumeArchiveKeyQuery{Scope: scope, ID: "daily"}, scope.Cluster, admin, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.node.OpenFrom(control.ArchiveKeyTransit(f.b), f.b.Admin, box)
	if err != nil || !bytes.Equal(got, f.key) {
		t.Fatal("the owner cannot open the box", err)
	}
	other := newRekeyFixture(t, scope, "other", 2, admin)
	if _, err := f.node.OpenFrom(control.ArchiveKeyTransit(other.b), f.b.Admin, box); err == nil {
		t.Fatal("the box opened for another archive")
	}
}

// A compromised owner answers with the header of another archive, of the same
// ID in another scope, or with a header that holds no box for this administrator.
func TestRekeyRefusesWhatTheOwnerSendsThatIsNotThisArchives(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	otherScope := scope
	otherScope.ID = "logs"
	admin := rekeyAdmin(t)
	q := api.VolumeArchiveKeyQuery{Scope: scope, ID: "daily"}

	// New form: another archive's header, even with the same ID in another scope.
	mine := newRekeyFixture(t, scope, "daily", 2, admin)
	theirs := newRekeyFixture(t, otherScope, "daily", 2, admin)
	r := mine.reply()
	r.Boxes = theirs.boxes
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, true); err == nil {
		t.Fatal("a header of the same ID in another scope was opened")
	}
	// Another recipient's boxes only.
	stranger := newRekeyFixture(t, scope, "daily", 2, rekeyAdmin(t))
	r = mine.reply()
	r.Boxes = stranger.boxes
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, true); err == nil {
		t.Fatal("another recipient's boxes were opened")
	}
	// A committed row for another archive than the one asked.
	r = mine.reply()
	if _, _, err := sealArchiveKey(r, api.VolumeArchiveKeyQuery{Scope: scope, ID: "weekly"}, scope.Cluster, admin, true); err == nil {
		t.Fatal("an answer for another archive was taken")
	}
	// A manifest bound to another archive.
	r = mine.reply()
	m := *r.Archive.Manifest
	m.Binding = [32]byte{1}
	r.Archive.Manifest = &m
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, true); err == nil {
		t.Fatal("a manifest bound to another archive was taken")
	}
}

// A 0.1.2.x package (box bound by the ID alone) is always refused unless the
// administrator says so: nothing in it ties it to the owner or the scope.
func TestRekeyOldFormAlwaysNeedsAcceptIDOnly(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	admin := rekeyAdmin(t)
	q := api.VolumeArchiveKeyQuery{Scope: scope, ID: "daily"}
	f := newRekeyFixture(t, scope, "daily", 1, admin)
	r := f.reply()
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil || !strings.Contains(err.Error(), "--accept-id-only") {
		t.Fatal("a 0.1.2.x package must be refused without --accept-id-only", err)
	}
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, true); err != nil {
		t.Fatal("--accept-id-only must let it through", err)
	}
}

// The leader relays the owner's statement and cannot change it: another seal
// key, another binding, another signer, or another owner in the binding is
// refused; an owner that rotated its identity key passes only on a valid chain.
func TestRekeyTrustsOnlyTheOwnersSignedSealKey(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	admin := rekeyAdmin(t)
	q := api.VolumeArchiveKeyQuery{Scope: scope, ID: "daily"}
	f := newRekeyFixture(t, scope, "daily", 2, admin)
	leader := func() api.VolumeArchiveKeyReply { return f.reply() }

	// The leader swaps the seal key under the owner's signature.
	r := leader()
	r.Seal.Seal = [32]byte{9}
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil {
		t.Fatal("a seal key the owner did not sign was taken")
	}
	// The leader swaps the unsigned field only: the tool never reads it.
	r = leader()
	r.SealKey = [32]byte{9}
	box, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.node.OpenFrom(control.ArchiveKeyTransit(f.b), f.b.Admin, box); err != nil || !bytes.Equal(got, f.key) {
		t.Fatal("the box was not sealed to the signed key", err)
	}
	// A statement for another archive (another binding).
	r = leader()
	other := newRekeyFixture(t, scope, "weekly", 2, admin)
	r.Seal = other.statement(other.id, f.node.Public())
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil {
		t.Fatal("a statement of another archive was taken")
	}
	// The leader signs with a key of its own.
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	r = leader()
	r.Seal = f.statement(stranger, [32]byte{9})
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil || !strings.Contains(err.Error(), keyFingerprint(f.b.Source.Owner.Key)) {
		t.Fatal("a statement signed by a key outside the owner's chain was taken", err)
	}
	// The leader names another owner in the binding: the digest changes, and the
	// owner's statement (and the box) is for the true binding.
	r = leader()
	r.Archive.Binding.Source.Owner.Key = publicOf(stranger)
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil {
		t.Fatal("a binding with another owner was taken")
	}
	// A rotated owner: its statement is signed by its new key, with a chain.
	next, rows := f.rotate(t)
	r = leader()
	r.Seal = f.statement(next, f.node.Public())
	r.Keys = rows
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err != nil {
		t.Fatal("a rotated owner's statement must pass", err)
	}
	// The chain is broken or missing.
	r.Keys = nil
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil {
		t.Fatal("a new key without a chain was taken")
	}
	r.Keys = []lifecycle.IdentityTransition{rows[0]}
	r.Keys[0].Proof.NewSignature = bytes.Repeat([]byte{1}, ed25519.SignatureSize)
	if _, _, err := sealArchiveKey(r, q, scope.Cluster, admin, false); err == nil {
		t.Fatal("a broken chain was taken")
	}
}

// A key file that is not the package's administrator key says which was
// expected and which was given (fingerprints, never keys).
func TestRekeyWrongAdminKeyNamesBothFingerprints(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	admin, other := rekeyAdmin(t), rekeyAdmin(t)
	f := newRekeyFixture(t, scope, "daily", 2, admin)
	_, _, err := sealArchiveKey(f.reply(), api.VolumeArchiveKeyQuery{Scope: scope, ID: "daily"}, scope.Cluster, other, false)
	if err == nil || !strings.Contains(err.Error(), keyFingerprint(admin.Public())) || !strings.Contains(err.Error(), keyFingerprint(other.Public())) {
		t.Fatal("the refusal must name both fingerprints", err)
	}
}
