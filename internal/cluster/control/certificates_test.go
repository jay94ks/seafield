// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func controlCertificate(t *testing.T, f *nodeStorageFixture, serial int64, request string) certstore.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{"shop.example"}, NotBefore: time.Unix(1, 0), NotAfter: time.Unix(100+serial, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	material := certstore.Material{Chain: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), Key: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})}
	defer material.Clear()
	v, err := certstore.Seal(f.p.Cluster, "admin", request, 2, material, bytes.Repeat([]byte{5}, 32), f.node)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A voter reports expired records; only a voter that is an enabled issuer may,
// only for the current book revision, and only the listed records go.
func TestCertificateExpiryReportDestroysTheListedRecords(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 5, "admin", "a.example")}, state.Applied)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 6, "admin", "b.example")}, state.Applied)
	report := CertificateExpiryReport{Schema: 1, Cluster: f.p.Cluster, Reporter: f.p.TrustRoot, RootRevision: f.s.Object(CertRecordsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 101, IDs: []certstore.CertID{5, 77}}
	report.Signature = ed25519.Sign(f.node, CertificateExpiryBytes(report))
	cmd, err := report.Command()
	if err != nil {
		t.Fatal(err)
	}
	if !f.p.AdmitModule(f.s, cmd) {
		t.Fatal("current control expiry report denied")
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != state.Applied {
		t.Fatal("expiry did not commit", result.Code, err)
	}
	book, err := f.p.CertRecords(next)
	if err != nil || len(book.Records) != 1 || book.Records[0].ID != 6 {
		t.Fatalf("book %+v %v", book, err)
	}
	// A stale book revision, an empty list, and a user key are refused.
	stale := report
	stale.Signature = ed25519.Sign(f.node, CertificateExpiryBytes(stale))
	if c, _ := stale.Command(); f.p.AdmitModule(next, c) {
		t.Fatal("a report for an old book revision was admitted")
	}
	// The refusal says which condition failed and the numbers, never a bare class.
	why := f.p.ExplainCertificateExpiry(next, stale)
	var refusal ExpiryRefusal
	if !errors.Is(why, ErrCatalog) || !errors.As(why, &refusal) || !strings.Contains(refusal.Reason, "records revision") || !strings.Contains(refusal.Reason, "reported") {
		t.Fatalf("stale reason %v", why)
	}
	empty := report
	empty.RootRevision, empty.IDs = next.Object(CertRecordsKey).Revision, nil
	empty.Signature = ed25519.Sign(f.node, CertificateExpiryBytes(empty))
	if c, _ := empty.Command(); f.p.AdmitModule(next, c) {
		t.Fatal("a report that lists nothing was admitted")
	}
	if why := f.p.ExplainCertificateExpiry(next, empty); !strings.Contains(fmt.Sprint(why), "lists 0 certificates") {
		t.Fatalf("empty reason %v", why)
	}
	user := report
	user.Reporter = [32]byte(f.manager.Public().(ed25519.PublicKey))
	user.RootRevision = next.Object(CertRecordsKey).Revision
	user.Signature = ed25519.Sign(f.manager, CertificateExpiryBytes(user))
	if c, _ := user.Command(); f.p.AdmitModule(next, c) {
		t.Fatal("user key became system expiry reporter")
	}
	if why := f.p.ExplainCertificateExpiry(next, user); !strings.Contains(fmt.Sprint(why), "not an enabled issuer") {
		t.Fatalf("user reason %v", why)
	}
	if why := f.p.ExplainCertificateExpiry(f.s, report); why != nil {
		t.Fatalf("a good report explained as refused: %v", why)
	}
}

// treeDomain adds name as a domain point of the ingress tree, owned by
// tenant (cluster-level when empty).
func treeDomain(t *testing.T, f *nodeStorageFixture, name, tenant string) {
	t.Helper()
	owner := tree.Owner{Kind: tree.OwnerCluster}
	if tenant != "" {
		owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: tenant}
	}
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, name, tree.DomainValue{Owner: owner})}}, state.Applied)
}

// The certificate store's registered domains are the ingress tree's domain
// points (P3-b): add-domain and the other store domain actions are gone.
func TestCertificateDomainsAreTreeDomainPoints(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", "add-domain", 0, json.RawMessage(`{"Name":"shop.example"}`), state.Forbidden)
	treeDomain(t, f, "shop.example", "")
	treeDomain(t, f, "team.example", "tenant")
	domains, err := f.p.TreeDomains(f.s)
	if err != nil || !slices.Equal(domains, []string{"shop.example", "team.example"}) {
		t.Fatal("domains", domains, err)
	}
	if got, _, err := f.p.TenantDomains(f.s, "tenant"); err != nil || !slices.Equal(got, []string{"team.example"}) {
		t.Fatal("tenant domains", got, err)
	}
	book, _ := f.p.IngressTree(f.s)
	f.apply("admin", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainRemove, "shop.example", nil)}}, state.Applied)
	if domains, err := f.p.TreeDomains(f.s); err != nil || !slices.Equal(domains, []string{"team.example"}) {
		t.Fatal("domain not removed", domains, err)
	}
}

func TestACMEResponderIsSystemAdminOnlyAndOnTheFirstPage(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("manager", "set-acme-responder", 0, ACMEResponderChange{"10.0.0.5:8402"}, state.Forbidden)
	f.apply("admin", "set-acme-responder", 0, ACMEResponderChange{"web:8402"}, state.Invalid)
	f.apply("admin", "set-acme-responder", 0, ACMEResponderChange{"0.0.0.0:8402"}, state.Invalid)
	f.apply("admin", "set-acme-responder", 0, ACMEResponderChange{""}, state.ConditionFailed)
	f.apply("admin", "set-acme-responder", 0, ACMEResponderChange{"10.0.0.5:8402"}, state.Applied)
	f.apply("admin", "set-acme-responder", 1, ACMEResponderChange{"10.0.0.5:8402"}, state.ConditionFailed)
	page, err := f.p.CertificatePage(f.s, f.sessions["admin"], 3, CertificateQuery{}, nil)
	if err != nil || page.ACMEResponder == nil || page.ACMEResponder.Address != "10.0.0.5:8402" || page.ACMEResponder.SetBy != "admin" {
		t.Fatal("responder missing", page, err)
	}
	f.apply("admin", "set-acme-responder", 1, ACMEResponderChange{""}, state.Applied)
	if b, err := f.p.ACMEResponder(f.s); err != nil || b.Responder != nil || b.Revision != 2 {
		t.Fatal("responder not cleared", err)
	}
	if page, err = f.p.CertificatePage(f.s, f.sessions["admin"], 3, CertificateQuery{}, nil); err != nil || page.ACMEResponder != nil || page.ResponderRevision != 2 {
		t.Fatal("the page does not carry the responder revision", page, err)
	}
}

// A tenant sees certificates linked to its own hosts only, without chain or
// key material.
func TestTenantCertificatesShowOnlyItsLinks(t *testing.T) {
	f := newNodeStorageFixture(t)
	v := controlCertificate(t, f, 1, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 5, "admin", v.Metadata.Hosts...)}, state.Applied)
	held := func(r certstore.CertRecord) (certstore.CertBody, bool) {
		return certstore.CertBody{ID: r.ID, Version: 1, Certificate: v}, r.ID == 5
	}
	treeDomain(t, f, "shop.example", "")
	rows, revision, err := f.p.TenantCertificates(f.s, "tenant", 3, held)
	if err != nil || revision != 1 || len(rows) != 0 {
		t.Fatal("cluster-level domain certificate shown to a tenant", rows, err)
	}
	book, _ := f.p.IngressTree(f.s)
	f.apply("admin", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainRemove, "shop.example", nil)}}, state.Applied)
	treeDomain(t, f, "shop.example", "tenant")
	rows, _, err = f.p.TenantCertificates(f.s, "tenant", 3, held)
	if err != nil || len(rows) != 1 || rows[0].ID != v.Metadata.ID || len(rows[0].Links) == 0 || rows[0].Links[0].Host != "shop.example" || rows[0].NotAfter != 101 {
		t.Fatal("own domain certificate", rows, err)
	}
	raw, _ := json.Marshal(rows)
	if bytes.Contains(raw, []byte("Sealed")) || bytes.Contains(raw, []byte("Chain")) || bytes.Contains(raw, []byte("UploadedBy")) {
		t.Fatal("tenant row exposed more than public facts", string(raw))
	}
	if rows, _, _ := f.p.TenantCertificates(f.s, "other", 3, held); len(rows) != 0 {
		t.Fatal("another tenant saw the certificate")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
