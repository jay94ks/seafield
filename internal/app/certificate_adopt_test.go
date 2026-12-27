// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// An exported certificate is adopted by a voter: it opens the box with the
// import key, answers the record to commit, and once that record is committed
// the first body is held by the voter and serves the old chain with the old
// key. The same export again answers the same record; another export of the
// same certificate, another bundle and a box that does not open are refused.
func TestAdoptCertificate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedMembers(t, ctx, t.TempDir(), admin, 3, 2)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "shop.example.com"}, DNSNames: []string{"shop.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey})
	in, err := certstore.Inspect(chain, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}

	epoch := openImportWindow(t, ctx, m, "open-1")
	item := func(bundle string, material []byte, seal [32]byte) api.AdoptCertificateQuery {
		data, _ := json.Marshal(certstore.AdoptData{Names: []string{"shop.example.com"}, Chain: string(chain)})
		a := exportbundle.Adoption{Kind: certstore.AdoptKind, OldID: in.Metadata.ID.String(), OldRevision: 4, BundleID: bundle, ImportEpoch: epoch, Data: data}
		a.ImportCluster, a.Boxes = boxFor(t, m.Nodes[0], epoch, bundle, exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data}, seal, material)
		a.Digest = exportbundle.AdoptionDigest(a)
		return api.AdoptCertificateQuery{Adoption: a, Request: "adopt-cert-1"}
	}
	send := func(q api.AdoptCertificateQuery) (api.AdoptCertificateReply, error) {
		return m.client.AdoptCertificate(ctx, m.Peer(0), m.session, q)
	}

	// A box sealed to nobody this cluster knows, or to the key of another
	// bundle, is refused and leaves nothing.
	otherPublic, otherPrivate, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer otherPrivate.Destroy()
	if _, err := send(item("b1", keyPEM, otherPublic)); err == nil {
		t.Fatal("a box sealed to another key was adopted")
	}
	wrongKey := item("b1", []byte("not a key"), sealKeyOf(t, m.Nodes[0]))
	if _, err := send(wrongKey); err == nil {
		t.Fatal("a key that is not the chain's was adopted")
	}

	good := item("b1", keyPEM, sealKeyOf(t, m.Nodes[0]))
	reply, err := send(good)
	if err != nil || reply.Record.Source != certstore.SourceAdopted || reply.Record.Adopted == nil || reply.Record.Adopted.OldID != in.Metadata.ID || reply.Record.Request != "adopt-cert-1" {
		t.Fatalf("adopt: %+v %v", reply, err)
	}
	m.Change(0, "adopt-cert-1", "create-cert-record", 0, control.CertRecordPut{Record: reply.Record})

	m.wait("the first body is held by the voter", func() bool {
		// The fixture runs no module loops: run the step the loop would.
		if view, err := m.Nodes[0].currentView(ctx); err == nil {
			_ = m.Nodes[0].reconcileCertificateBodies(ctx, view)
		}
		b, err := m.Nodes[0].certLive().Get(reply.Record.ID)
		return err == nil && b.Version == 1 && b.Certificate.Metadata.ID == in.Metadata.ID
	})
	body, err := m.Nodes[0].certLive().Get(reply.Record.ID)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := certstore.OpenMaterial(body.Certificate, mustVoterKey(t, m.Nodes[0], in.Metadata.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	if _, err := tls.X509KeyPair(opened.Chain, opened.Key); err != nil {
		t.Fatal("the adopted key does not serve the old chain", err)
	}

	// The same export again: the same record; another export of the same
	// certificate: refused.
	again, err := send(good)
	if err != nil || again.Record.ID != reply.Record.ID {
		t.Fatalf("again: %+v %v", again, err)
	}
	if _, err := send(item("b2", keyPEM, sealKeyOf(t, m.Nodes[0]))); err == nil {
		t.Fatal("another export of an adopted certificate was adopted")
	}

	// A cluster backup carries the body exactly as held: sealed, never the
	// plain key. Putting it back into a server that holds nothing gives that
	// server the same body again.
	view, err := m.Nodes[0].currentView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	section, missing, err := m.Nodes[0].backupCertificates(view.State)
	if err != nil || missing != 0 || len(section) == 0 {
		t.Fatalf("backup section: %d bytes, %d missing, %v", len(section), missing, err)
	}
	if bytes.Contains(section, rawKey) || bytes.Contains(section, keyPEM) || bytes.Contains(section, key.D.Bytes()) {
		t.Fatal("the backup holds the private key unsealed")
	}
	bodies, err := certstore.DecodeBackupBodies(m.Cluster, section)
	if err != nil || len(bodies) != 1 || bodies[0].ID != reply.Record.ID || bodies[0].Version != body.Version {
		t.Fatalf("decoded %+v %v", bodies, err)
	}
	restored := m.Nodes[2]
	if _, err := restored.certLive().Get(reply.Record.ID); err == nil {
		t.Fatal("the target already holds the body")
	}
	var members []clusterbackup.Member
	for i, n := range m.Nodes {
		members = append(members, clusterbackup.Member{ID: m.Configs[i].Node.ID, Key: n.commandIdentity().Public})
	}
	kept, refused, err := restored.putBackBodies(m.Policy, view.State, members, bodies)
	if err != nil || kept != 1 || len(refused) != 0 {
		t.Fatalf("put back: kept %d refused %v %v", kept, refused, err)
	}
	back, err := restored.certLive().Get(reply.Record.ID)
	if err != nil || back.Version != body.Version || back.Certificate.Digest() != body.Certificate.Digest() {
		t.Fatalf("restored body %+v %v", back, err)
	}
	// The key still opens with the data key kept for it: exporting from the
	// backup gives the certificate and key the cluster served.
	opened2, err := certstore.OpenMaterial(back.Certificate, mustVoterKey(t, m.Nodes[0], in.Metadata.ID))
	if err != nil || !bytes.Equal(opened2.Key, opened.Key) {
		t.Fatal("the restored body does not open to the same key", err)
	}
	opened2.Clear()
	// The same section travels in the backup file a voter streams, and
	// through a non-voter that hands the request to the leader.
	backupKey, _ := clusterbackup.KeyFromFile(bytes.Repeat([]byte{3}, 32))
	recipient, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	m.Change(0, "backup-1", "cluster-backup", 0, control.ClusterBackupChange{Operation: "backup-1", Recipient: recipient.Public()})
	for _, via := range []int{0, 2} {
		file, err := backupFile(t, ctx, m, via, "backup-1", recipient, backupKey)
		if err != nil {
			t.Fatal("backup via", via, err)
		}
		manifest, err := clusterbackup.Verify(bytes.NewReader(file), backupKey)
		if err != nil || manifest.CertificatesSize != uint64(len(section)) || manifest.CertificatesMissing != 0 {
			t.Fatalf("backup via %d: %+v %v", via, manifest, err)
		}
		c, rest, err := clusterbackup.Open(bytes.NewReader(file), backupKey)
		if err != nil {
			t.Fatal(err)
		}
		_, got, secrets, err := clusterbackup.Sections(c.Manifest, rest)
		if err != nil || !bytes.Equal(got, section) {
			t.Fatal("the section in the file is not the one the voter held", via, err)
		}
		// The secret items: the certificate's data key, sealed to the backup's
		// recipient, never plain, and nothing missing.
		items, err := clusterbackup.DecodeSecrets(secrets)
		wantKey := mustVoterKey(t, m.Nodes[0], in.Metadata.ID)
		if err != nil || len(items) != 1 || items[0].Kind != certKeyKind || items[0].ID != certKeyItem(in.Metadata.ID).ID || len(c.Manifest.SecretsMissing) != 0 || c.Manifest.SecretsSize != uint64(len(secrets)) {
			t.Fatalf("secret items via %d: %+v %v", via, items, err)
		}
		if bytes.Contains(secrets, wantKey) || bytes.Contains(secrets, keyPEM) {
			t.Fatal("the secret section holds a key unsealed")
		}
		kept, err := clusterbackup.RecipientFromPrivate(c.RecipientKey)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := kept.OpenItem(c.Manifest.Cluster, c.Manifest.Operation, items[0])
		if err != nil || !bytes.Equal(plain, wantKey) {
			t.Fatal("the file's recipient does not open the key item", err)
		}
		clear(plain)
		if via == 0 {
			// A restore puts the item into the new server's own box, and only
			// the certificate it belongs to takes it.
			rb, err := ReadRestoreBackup(bytes.NewReader(file), backupKey)
			if err != nil {
				t.Fatal(err)
			}
			target, err := m.Nodes[2].certKeyOwnNode()
			if err != nil {
				t.Fatal(err)
			}
			_ = (nodeseal.BoltStore{DB: m.Nodes[2].reports}).Delete(certKeyItem(in.Metadata.ID))
			if _, err := target.Open(certKeyItem(in.Metadata.ID)); err == nil {
				t.Fatal("the new server already holds the key")
			}
			stray := rb.items
			rb.items = nil
			for _, it := range stray {
				it.ID = "00" + it.ID[2:]
				rb.items = append(rb.items, it)
			}
			if counts, err := m.Nodes[2].restoreSecretItems(rb); err != nil || len(counts) != 1 || counts[0].Kept != 0 || counts[0].Skipped != 1 {
				t.Fatal("an item that names no certificate", counts, err)
			}
			if k, err := target.Open(certKeyItem(in.Metadata.ID)); err == nil {
				clear(k)
				t.Fatal("an item that names no certificate was kept")
			}
			// An item sealed at another revision than its record holds is skipped.
			recipientKey, err := clusterbackup.RecipientFromPrivate(rb.recipient)
			if err != nil {
				t.Fatal(err)
			}
			late, err := clusterbackup.SealItem(recipientKey.Public(), rb.Manifest.Cluster, rb.Manifest.Operation, certKeyKind, certKeyItem(in.Metadata.ID).ID, 2, wantKey)
			if err != nil {
				t.Fatal(err)
			}
			rb.items = []clusterbackup.SecretItem{late}
			if counts, err := m.Nodes[2].restoreSecretItems(rb); err != nil || len(counts) != 1 || counts[0].Kept != 0 || counts[0].Skipped != 1 {
				t.Fatal("an item at another revision was kept", counts, err)
			}
			if k, err := target.Open(certKeyItem(in.Metadata.ID)); err == nil {
				clear(k)
				t.Fatal("an item at another revision reached the box")
			}
			rb.items = stray
			if counts, err := m.Nodes[2].restoreSecretItems(rb); err != nil || len(counts) != 1 || counts[0].Kind != certKeyKind || counts[0].Kept != 1 || counts[0].Skipped != 0 {
				t.Fatal("the item was not kept", counts, err)
			}
			got, err := target.Open(certKeyItem(in.Metadata.ID))
			if err != nil || !bytes.Equal(got, wantKey) {
				t.Fatal("the restored key is not the cluster's", err)
			}
			clear(got)
			rb.Clear()
		}
		clear(c.RecipientKey)
		clear(wantKey)
	}
	// Signers outside the backup's members, or a record the state does not
	// have, are refused.
	other := m.Nodes[1]
	if _, refused, _ := other.putBackBodies(m.Policy, view.State, nil, bodies); len(refused) != 1 || refused[0].ID != reply.Record.ID || refused[0].Reason != certstore.RefuseSigner {
		t.Fatalf("a body signed by a node outside the backup was taken or refused without its reason: %v", refused)
	}
	// A key this voter cannot open does not stop the backup: it is counted by
	// kind, and the section holds nothing for it.
	if err := (nodeseal.BoltStore{DB: m.Nodes[0].reports}).Delete(certKeyItem(in.Metadata.ID)); err != nil {
		t.Fatal(err)
	}
	none, lost, err := m.Nodes[0].backupSecrets(ctx, view.State, recipient.Public(), "backup-2")
	if err != nil || len(none) != 0 || len(lost) != 1 || lost[0].Kind != certKeyKind || lost[0].Count != 1 {
		t.Fatalf("a missing key: %d bytes, %v, %v", len(none), lost, err)
	}
}

// mustVoterKey is the data key of certificate id from this voter's own box.
func mustVoterKey(t *testing.T, r *Runtime, id certstore.ID) []byte {
	t.Helper()
	node, err := r.certKeyOwnNode()
	if err != nil {
		t.Fatal(err)
	}
	k, err := node.Open(certKeyItem(id))
	if err != nil {
		t.Fatal("this voter holds no key for the certificate:", err)
	}
	return k
}

// adoptedFixtureCertificate adopts one certificate into the cluster of m the
// way an operator's `cluster import` does, waits for the voter at index 0 to
// hold the first body, and returns the committed record, the leaf's old id
// and the certificate's DER.
func adoptedFixtureCertificate(t *testing.T, ctx context.Context, m *managedVoters) (certstore.CertRecord, certstore.ID, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "keep.example.com"}, DNSNames: []string{"keep.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey})
	in, err := certstore.Inspect(chain, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	epoch := openImportWindow(t, ctx, m, "open-fixture")
	data, _ := json.Marshal(certstore.AdoptData{Names: []string{"keep.example.com"}, Chain: string(chain)})
	a := exportbundle.Adoption{Kind: certstore.AdoptKind, OldID: in.Metadata.ID.String(), OldRevision: 4, BundleID: "fixture", ImportEpoch: epoch, Data: data}
	a.ImportCluster, a.Boxes = boxFor(t, m.Nodes[0], epoch, "fixture", exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data}, sealKeyOf(t, m.Nodes[0]), keyPEM)
	a.Digest = exportbundle.AdoptionDigest(a)
	reply, err := m.client.AdoptCertificate(ctx, m.Peer(0), m.session, api.AdoptCertificateQuery{Adoption: a, Request: "adopt-fixture"})
	if err != nil {
		t.Fatal("adopt", err)
	}
	m.Change(0, "adopt-fixture", "create-cert-record", 0, control.CertRecordPut{Record: reply.Record})
	m.wait("the voter holds the first body", func() bool {
		if view, err := m.Nodes[0].currentView(ctx); err == nil {
			_ = m.Nodes[0].reconcileCertificateBodies(ctx, view)
		}
		b, err := m.Nodes[0].certLive().Get(reply.Record.ID)
		return err == nil && b.Version == 1
	})
	return reply.Record, in.Metadata.ID, der
}

// A secret item is bounded by the largest kind: a vault value of the largest
// size must be sealable, or one big value would refuse a whole backup.
func TestSecretItemBoundCoversTheLargestKind(t *testing.T) {
	if clusterbackup.MaxSecretItem < secrets.MaxBuiltinValue {
		t.Fatalf("a vault value may take %d bytes, an item only %d", secrets.MaxBuiltinValue, clusterbackup.MaxSecretItem)
	}
	r, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clusterbackup.SealItem(r.Public(), [32]byte{1}, "op", "vault-value", "x", 1, make([]byte, secrets.MaxBuiltinValue)); err != nil {
		t.Fatal("the largest vault value does not seal", err)
	}
}
