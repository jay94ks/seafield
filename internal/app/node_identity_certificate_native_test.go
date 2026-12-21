// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/userauth"

	bolt "go.etcd.io/bbolt"
)

// This extends the existing native fixture and its owned ingress rollback.
// No additional daemon/node or native certificate proof is manufactured.
func prepareIdentityCertificate(t *testing.T, ctx context.Context, r *Runtime, user userauth.Client, peer sfcp.Peer, session access.Session, change func(string, string, uint64, any)) {
	t.Helper()
	registerTestDomain(t, ctx, user, peer, session, change, "app.test")
	material, _ := rq7Certificate(t, "app.test")
	defer material.Clear()
	v, err := user.WriteCertificate(ctx, peer, session, userauth.CertificateInput{Request: "identity-server-request", Chain: material.Chain, Key: material.Key})
	if err != nil {
		t.Fatal("original certificate input", err)
	}
	putCertificate(t, change, v)
	other, _ := rq7Certificate(t, "app.test")
	defer other.Clear()
	pending, err := user.WriteCertificate(ctx, peer, session, userauth.CertificateInput{Request: "identity-pending-request", Chain: other.Chain, Key: other.Key})
	if err != nil || pending.Sealer != r.Identity.Public {
		t.Fatal("original pending certificate receipt", err)
	}
}

// prepareIngressCertificate stores the certificate the managed ingress
// fixture serves for app.test; TLS listeners choose it by host.
func prepareIngressCertificate(t *testing.T, ctx context.Context, user userauth.Client, peer sfcp.Peer, session access.Session, change func(string, string, uint64, any)) {
	t.Helper()
	registerTestDomain(t, ctx, user, peer, session, change, "app.test")
	material, _ := rq7Certificate(t, "app.test")
	defer material.Clear()
	v, err := user.WriteCertificate(ctx, peer, session, userauth.CertificateInput{Request: "app-test-request", Chain: material.Chain, Key: material.Key})
	if err != nil {
		t.Fatal("ingress certificate input", err)
	}
	putCertificate(t, change, v)
}

// registerTestDomain adds a cluster domain once, so stored certificates
// treeDomainOps are the ingress tree ops that make name a domain point owned
// by tenant (cluster-level when empty), from view; none when it already is.
func treeDomainOps(t *testing.T, view control.IngressTreeView, name, tenant string) []tree.Op {
	t.Helper()
	owner := tree.Owner{Kind: tree.OwnerCluster}
	if tenant != "" {
		owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: tenant}
	}
	for _, p := range view.Tree.Points {
		if p.Domain && p.Address.Host == name {
			if p.Owner == owner {
				return nil
			}
			raw, _ := json.Marshal(tree.DelegateValue{Kind: tree.PointHost, Owner: owner})
			return []tree.Op{{Op: tree.OpDelegate, Address: name, Value: raw}}
		}
	}
	raw, _ := json.Marshal(tree.DomainValue{Owner: owner})
	return []tree.Op{{Op: tree.OpDomainAdd, Address: name, Value: raw}}
}

// changeTreeDomain sends the ops of treeDomainOps as one ingress-tree-change.
func changeTreeDomain(t *testing.T, view control.IngressTreeView, change func(string, string, uint64, any), id, name, tenant string) {
	t.Helper()
	if ops := treeDomainOps(t, view, name, tenant); len(ops) > 0 {
		change(id, control.IngressTreeChangeAction, view.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: ops})
	}
}

// registerTestDomain adds name as a cluster-level domain point of the
// ingress tree if it is not one yet, so certificates under it get links.
func registerTestDomain(t *testing.T, ctx context.Context, user userauth.Client, peer sfcp.Peer, session access.Session, change func(string, string, uint64, any), name string) {
	t.Helper()
	reply, err := user.IngressTree(ctx, peer, session, control.IngressClusterScope)
	if err != nil {
		t.Fatal("read ingress tree", err)
	}
	for _, p := range reply.View.Tree.Points {
		if p.Domain && p.Address.Host == name {
			return
		}
	}
	changeTreeDomain(t, reply.View, change, "domain-"+name, name, "")
}

// giveTestDomain makes name a domain point owned by tenant, so the tenant's
// routes under it open.
func giveTestDomain(t *testing.T, ctx context.Context, user userauth.Client, peer sfcp.Peer, session access.Session, change func(string, string, uint64, any), name, tenant string) {
	t.Helper()
	reply, err := user.IngressTree(ctx, peer, session, control.IngressClusterScope)
	if err != nil {
		t.Fatal("read ingress tree", err)
	}
	changeTreeDomain(t, reply.View, change, "domain-"+name+"-"+tenant, name, tenant)
}

// storedByRequest finds the certificate an original request created: the
// committed record names its creator and request, and the node that sealed the
// upload still holds the sealed receipt.
func storedByRequest(t *testing.T, owners []*Runtime, policy control.Policy, st state.State, request string) certstore.Certificate {
	t.Helper()
	book, err := policy.CertRecords(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range book.Records {
		if rec.Request != request {
			continue
		}
		for _, owner := range owners {
			if v, err := owner.certificateNative().Recover(rec.Creator, request); err == nil {
				return v
			}
		}
	}
	t.Fatal("stored certificate missing", request)
	return certstore.Certificate{}
}

// putCertificate publishes an upload's receipt as a certificate record.
func putCertificate(t *testing.T, change func(string, string, uint64, any), v certstore.Certificate) {
	t.Helper()
	put, err := control.NewCertRecordPut(v, certstore.SourceUpload)
	if err != nil {
		t.Fatal(err)
	}
	change(v.Request, "create-cert-record", 0, put)
}

// certificateReadFor is the read a consumer makes for the live record created
// by version's request.
func certificateReadFor(t *testing.T, r *Runtime, policy control.Policy, st state.State, version certstore.Certificate, host string) control.CertificateMaterialRead {
	t.Helper()
	book, err := policy.CertRecords(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range book.Records {
		if rec.Request == version.Request {
			return control.CertificateMaterialRead{Schema: 2, Cluster: policy.Cluster, Consumer: r.Identity.Public, Certificate: version.Digest(), ID: version.Metadata.ID, Record: rec.ID, Host: host, At: time.Now().Unix()}
		}
	}
	t.Fatal("certificate record missing", version.Request)
	return control.CertificateMaterialRead{}
}

// storeFileCertificate puts a fixture's PEM files into the store.
func storeFileCertificate(t *testing.T, ctx context.Context, user userauth.Client, peer sfcp.Peer, session access.Session, change func(string, string, uint64, any), chainFile, keyFile string) {
	t.Helper()
	chain, err := os.ReadFile(chainFile)
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	in, err := certstore.Inspect(chain, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range in.Metadata.Hosts {
		if d, ok := certstore.NormalizeDomain(strings.TrimPrefix(host, "*.")); ok {
			registerTestDomain(t, ctx, user, peer, session, change, d)
		}
	}
	v, err := user.WriteCertificate(ctx, peer, session, userauth.CertificateInput{Request: "fixture-certificate", Chain: chain, Key: key})
	if err != nil {
		t.Fatal("fixture certificate input", err)
	}
	putCertificate(t, change, v)
}

func certificateNativeRecords(t *testing.T, r *Runtime) map[string][]byte {
	t.Helper()
	records := map[string][]byte{}
	if err := r.reports.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte("certificate-native-2"))
		if bucket == nil {
			return storage.ErrMissing
		}
		return bucket.ForEach(func(k, v []byte) error { records[string(k)] = bytes.Clone(v); return nil })
	}); err != nil {
		t.Fatal("read original certificate namespace", err)
	}
	return records
}

func captureIdentityCertificate(t *testing.T, ctx context.Context, runtime **Runtime, user *userauth.Client, peer *sfcp.Peer, session *access.Session, policy control.Policy) func() {
	t.Helper()
	original := *runtime
	view, err := original.currentView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	version := storedByRequest(t, []*Runtime{original}, policy, view.State, "identity-server-request")
	pending, err := original.certificateNative().Recover(session.User, "identity-pending-request")
	if err != nil {
		t.Fatal(err)
	}
	records := certificateNativeRecords(t, original)
	old := original.Identity.Public
	return func() {
		t.Helper()
		current := *runtime
		retained, ok := current.nativeOwner(old)
		if !ok {
			t.Fatal("original certificate namespace lost")
		}
		currentView, err := current.currentView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		key, err := current.voterKey(currentView.State, version.Metadata.ID)
		if err != nil {
			t.Fatal("current runtime cannot open original envelope", err)
		}
		if _, err = certstore.Open(version, key); err != nil {
			clear(key)
			t.Fatal(err)
		}
		clear(key)
		recovered, err := user.WriteCertificate(ctx, *peer, *session, userauth.CertificateInput{Request: "identity-pending-request", Recover: true})
		if err != nil || recovered.Digest() != pending.Digest() || recovered.Sealer != old || !bytes.Equal(recovered.SealedKey, pending.SealedKey) || !bytes.Equal(recovered.Signature, pending.Signature) {
			t.Fatal("current TLS recovery replaced original certificate receipt", err)
		}
		if _, err = user.WriteCertificate(ctx, *peer, *session, userauth.CertificateInput{Request: "not-original", Recover: true}); err == nil {
			t.Fatal("missing recovery created certificate")
		}
		replacement, _ := rq7Certificate(t, "app.test")
		_, replayErr := user.WriteCertificate(ctx, *peer, *session, userauth.CertificateInput{Request: "identity-pending-request", Chain: replacement.Chain, Key: replacement.Key})
		replacement.Clear()
		if replayErr == nil {
			t.Fatal("original certificate request allocated again under current identity")
		}
		// The retained Source/Consumer identifies the original ingress. The wire
		// authenticates the current key and the common quorum view rechecks it.
		q := certificateReadFor(t, retained, policy, currentView.State, version, "app.test")
		if q.Consumer != old {
			t.Fatal("original ingress source not retained")
		}
		target, ok := current.resourcePeerForKey(ctx, version.Sealer)
		if !ok || [32]byte(target.Key) != current.Identity.Public {
			t.Fatal("original sealer did not resolve to current peer")
		}
		client, err := sfcp.NewTransport(current.Identity, policy.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) { return current.Mesh.Peer(key) })
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		conn, err := client.Dial(ctx, target)
		if err != nil {
			t.Fatal("current actual TLS material connection", err)
		}
		raw, _ := json.Marshal(certificateRequest{Read: &q})
		body, err := conn.FetchCertificateMaterial(ctx, raw)
		if err != nil {
			t.Fatal("current TLS fetch of original certificate", err)
		}
		reply, decodeErr := schema.Decode[certificateKeyReply](body)
		clear(body)
		if decodeErr != nil || reply.Schema != 1 || reply.Certificate != version.Digest() {
			clear(reply.Key)
			t.Fatal("material changed original digest", decodeErr)
		}
		_, openErr := certstore.Open(version, reply.Key)
		clear(reply.Key)
		if openErr != nil {
			t.Fatal("current wire cannot unwrap original version", openErr)
		}
		for _, mutate := range []func(*control.CertificateMaterialRead){func(q *control.CertificateMaterialRead) { q.Source.Revision++ }, func(q *control.CertificateMaterialRead) { q.Certificate[0] ^= 1 }, func(q *control.CertificateMaterialRead) { q.Consumer[0] ^= 1 }} {
			bad := q
			mutate(&bad)
			raw, _ = json.Marshal(certificateRequest{Read: &bad})
			body, err = conn.FetchCertificateMaterial(ctx, raw)
			clear(body)
			if err == nil {
				t.Fatal("changed original certificate/source accepted")
			}
		}
		oldClient, err := sfcp.NewTransport(retained.Identity, policy.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) { return current.Mesh.Peer(key) })
		if err != nil {
			t.Fatal(err)
		}
		defer oldClient.Close()
		attempt, stop := context.WithTimeout(ctx, 5*time.Second)
		_, err = oldClient.Dial(attempt, target)
		stop()
		if err == nil {
			t.Fatal("retired certificate sealer authenticated current transport")
		}
		after := certificateNativeRecords(t, retained)
		if len(after) != len(records) {
			t.Fatal("original namespace allocated/replaced certificate records")
		}
		for k, raw := range records {
			if !bytes.Equal(raw, after[k]) {
				t.Fatal("identity rotation rewrote original certificate ciphertext/receipt")
			}
		}
	}
}
