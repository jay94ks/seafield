// SPDX-License-Identifier: Apache-2.0

package app

import (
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
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/identity"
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
	for _, r := range m.Nodes[:2] {
		for !r.certificateNative().HasMaster() {
			if ctx.Err() != nil {
				t.Fatal("voter never received the master key")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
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

	m.Change(0, "open-1", control.OpenImportKeyAction, 0, control.ImportKeyChange{})
	ik, err := m.client.ImportKey(ctx, m.Peer(0), m.session)
	if err != nil || !ik.Open {
		t.Fatal("import key did not open", err)
	}
	item := func(bundle string, material []byte, seal [32]byte) api.AdoptCertificateQuery {
		data, _ := json.Marshal(certstore.AdoptData{Names: []string{"shop.example.com"}, Chain: string(chain)})
		a := exportbundle.Adoption{Kind: certstore.AdoptKind, OldID: in.Metadata.ID.String(), OldRevision: 4, BundleID: bundle, Data: data}
		box, err := exportseal.Seal(seal, exportbundle.AAD(exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data}, bundle, seal), material)
		if err != nil {
			t.Fatal(err)
		}
		a.Sealed = box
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
	wrongKey := item("b1", []byte("not a key"), ik.Public)
	if _, err := send(wrongKey); err == nil {
		t.Fatal("a key that is not the chain's was adopted")
	}

	good := item("b1", keyPEM, ik.Public)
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
	if _, err := send(item("b2", keyPEM, ik.Public)); err == nil {
		t.Fatal("another export of an adopted certificate was adopted")
	}
}

func mustVoterKey(t *testing.T, r *Runtime, id certstore.ID) []byte {
	t.Helper()
	master, err := r.certificateMaster()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(master)
	k, err := certstore.Derive(master, id)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
