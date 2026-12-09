// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

func userCertificateMaterial(t *testing.T) certstore.Material {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"shop.example"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return certstore.Material{Chain: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), Key: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})}
}
func TestCertificateSensitiveInputCannotMixSecretApprovalOrOrdinarySelectors(t *testing.T) {
	q := SecretRequest{Schema: 1, Nonce: [32]byte{1}, Mode: "certificate", ID: "once", Certificate: &CertificateInput{Request: "once", Chain: []byte("chain"), Key: []byte("private")}}
	if !validSecretRequest(q) {
		t.Fatal("bounded certificate input rejected")
	}
	for _, edit := range []func(*SecretRequest){func(q *SecretRequest) { q.Realm = "tenant" }, func(q *SecretRequest) { q.Mode = "execute" }, func(q *SecretRequest) { q.ID = "other" }, func(q *SecretRequest) { q.Values = map[string][]byte{"key": []byte("private")} }, func(q *SecretRequest) { q.Password = []byte("password") }, func(q *SecretRequest) { q.Origin = &control.UserOperation{} }} {
		bad := q
		edit(&bad)
		if validSecretRequest(bad) {
			t.Fatal("mixed sensitive purpose accepted")
		}
	}
	recover := CertificateInput{Request: "once", Recover: true}
	if !validCertificateInput(recover) {
		t.Fatal("public result recovery rejected")
	}
	recover.Key = []byte("private")
	if validCertificateInput(recover) {
		t.Fatal("recovery accepted private material")
	}
}

func TestCertificateInputJournalKeepsOneDispatchAndOriginalOwner(t *testing.T) {
	home, c, session, node := journalFixture(t)
	intent, err := StageCertificateIntent(home, c, session, CertificateIntent{ID: "once", Owner: node.Public})
	if err != nil || intent.Dispatched {
		t.Fatal(err)
	}
	if err = UpdateCertificateIntent(home, c, session, "once", nil); err != nil {
		t.Fatal(err)
	}
	if err = UpdateCertificateIntent(home, c, session, "once", nil); err == nil {
		t.Fatal("second private dispatch admitted")
	}
	loaded, err := LoadCertificateIntent(home, c, session, "once")
	if err != nil || !loaded.Dispatched || loaded.Owner != node.Public {
		t.Fatal("original unknown input reset", err)
	}
	m := userCertificateMaterial(t)
	defer m.Clear()
	v, err := certstore.Seal(c.Cluster, session.User, "once", time.Now().Unix(), m, bytes.Repeat([]byte{8}, 32), node.Private)
	if err != nil {
		t.Fatal(err)
	}
	if err = UpdateCertificateIntent(home, c, session, "once", &v); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadCertificateIntent(home, c, session, "once")
	if err != nil || loaded.Fact == nil || loaded.Fact.Digest() != v.Digest() {
		t.Fatal(err)
	}
	root, err := operationRoot(home, c, session.User, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	raw, err := root.ReadFile(certificateIntentName("once"))
	if err != nil || bytes.Contains(raw, m.Key) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(m.Key))) {
		t.Fatal("journal retained private input", err)
	}
	if _, err = StageCertificateIntent(home, c, session, CertificateIntent{ID: "once", Owner: [32]byte{9}}); !errors.Is(err, ErrPrivateState) {
		t.Fatal("original input target replaced", err)
	}
}

// A certificate put or a build run is never signed before the time a server
// stamped in its payload, so a CLI clock a few seconds behind the servers
// does not make sfcd refuse it; other changes keep this computer's time.
func TestCertificatePutSignedNotBeforeUpload(t *testing.T) {
	payload, err := json.Marshal(control.CertificatePut{Certificate: certstore.Certificate{Metadata: certstore.Metadata{UploadedAt: 1_000_005}}})
	if err != nil {
		t.Fatal(err)
	}
	put := control.Change{Action: "put-certificate", Payload: payload}
	if at := operationTime(put, 1_000_000); at != 1_000_005 {
		t.Fatal("behind the sealer", at)
	}
	if at := operationTime(put, 1_000_009); at != 1_000_009 {
		t.Fatal("after the sealer", at)
	}
	start, err := json.Marshal(control.ImageBuildJobStart{At: 1_000_007})
	if err != nil {
		t.Fatal(err)
	}
	if at := operationTime(control.Change{Action: "begin-image-build", Payload: start}, 1_000_000); at != 1_000_007 {
		t.Fatal("behind the build plan", at)
	}
	// lab 2026-11-30: an empty-node drain and a first gateways set were
	// refused invalid when the CLI clock was behind the plan/evidence time.
	drain, err := json.Marshal(control.NodeDrainChange{At: 1_000_004, ID: "jay3", Operation: "op"})
	if err != nil {
		t.Fatal(err)
	}
	if at := operationTime(control.Change{Action: "drain-node", Payload: drain}, 1_000_000); at != 1_000_004 {
		t.Fatal("behind the drain plan", at)
	}
	gateways, err := json.Marshal(control.NodeGatewaysChange{Node: "vps1", Evidence: &control.NodeGatewaysEvidence{At: 1_000_003}})
	if err != nil {
		t.Fatal(err)
	}
	if at := operationTime(control.Change{Action: "set-node-gateways", Payload: gateways}, 1_000_000); at != 1_000_003 {
		t.Fatal("behind the gateway evidence", at)
	}
	if at := operationTime(control.Change{Action: "add-domain", Payload: payload}, 1_000_000); at != 1_000_000 {
		t.Fatal("other action", at)
	}
}

// Right after a login, a computer whose clock is behind the issuing server
// signs at the session's IssuedAt, so the original stays valid instead of
// being refused for good as signed before its session.
func TestOperationSignedNotBeforeSession(t *testing.T) {
	_, c, session, _ := journalFixture(t)
	raw, _ := control.ChangeBytes("set-acme-responder", session.User, 1, control.ACMEResponderChange{Address: "10.0.0.5:8402"})
	var change control.Change
	_ = json.Unmarshal(raw, &change)
	at := signingTime(change, session, session.IssuedAt-5)
	op, err := c.prepareOperation(session, "behind", change, 1, 1, at)
	if err != nil || at != session.IssuedAt || op.VerifyOriginal(c.Cluster) != nil {
		t.Fatal("signed before its session", at, session.IssuedAt, err)
	}
	if at := signingTime(change, session, session.IssuedAt+7); at != session.IssuedAt+7 {
		t.Fatal("clock ahead of the session not kept", at)
	}
}
