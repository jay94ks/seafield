// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// Reuses the existing joined node-b and the original user session. Only a
// requester transport is added; no issuer, owner, DB or native app moves.
func rq7FollowerCertificateClient(t *testing.T, ctx context.Context, a, b *Runtime, original userauth.Client, source sfcp.Peer, p control.Policy) (userauth.Client, sfcp.Peer) {
	t.Helper()
	if b.Engine().IsLeader() {
		t.Fatal("second native owner unexpectedly became leader")
	}
	view, err := b.currentView(ctx)
	if err != nil || view.Local {
		t.Fatal("non-voter did not consume a current quorum prefix", err)
	}
	members, err := p.Members(view.State)
	if err != nil {
		t.Fatal(err)
	}
	nonvoter := false
	for _, member := range members.Entries {
		if member.Peer.ID == "node-b" && member.Peer.Key == b.Identity.Actor() {
			nonvoter = !member.Peer.Voter
		}
	}
	provider, ok := a.Mesh.Peer(sfcp.Identity(b.Identity.Public))
	if !nonvoter || !ok || !provider.Member || !provider.Respond || !members.WorkKey(b.Identity.Public) {
		t.Fatal("existing second native provider is not the installed non-voter")
	}
	mesh, err := sfcp.NewTransport(original.Self, original.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) {
		if key == source.Key {
			return source, true
		}
		return provider, key == provider.Key
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mesh.Close() })
	client := original
	client.Mesh, client.Peers = mesh, []sfcp.Peer{source, provider}
	return client, provider
}

func rq7PrepareFollowerCertificate(t *testing.T, ctx context.Context, a, b *Runtime, user userauth.Client, provider sfcp.Peer, session access.Session, request string, material certstore.Material) certstore.Certificate {
	t.Helper()
	v, err := user.WriteCertificate(ctx, provider, session, userauth.CertificateInput{Request: request, Chain: material.Chain, Key: material.Key})
	if err != nil || v.Sealer != b.Identity.Public {
		t.Fatal("protected input left its original non-voter provider", err)
	}
	again, err := user.WriteCertificate(ctx, provider, session, userauth.CertificateInput{Request: request, Recover: true})
	if err != nil || again.Digest() != v.Digest() || !bytes.Equal(again.Signature, v.Signature) {
		t.Fatal("non-voter recovery changed original provider receipt", err)
	}
	if _, err := a.certificateNative().Recover(session.User, request); err == nil {
		t.Fatal("protected input was also initialized on the leader")
	}
	return v
}

// The first internal certificate is sealed on node-b and consumed by node-a's
// actual TLS gateway. Check the same member material handler's original source
// fence, including malformed/stale selectors, while node-b remains nonleader.
func rq7FollowerCertificateMaterialBoundary(t *testing.T, ctx context.Context, a, b *Runtime, p control.Policy, read func() cluster.View) {
	t.Helper()
	if b.Engine().IsLeader() {
		t.Fatal("certificate provider moved to consensus leader")
	}
	st := read().State
	v := storedByRequest(t, []*Runtime{b, a}, p, st, "rq7-cert-internal")
	if v.Sealer != b.Identity.Public {
		t.Fatal("original non-voter certificate missing")
	}
	item := certKeyItem(v.Metadata.ID)
	// The voter holds the key: it opens from its own box and opens the certificate.
	view := read()
	key, err := a.openCertKey(ctx, view, v.Metadata.ID, v.KeyID, true)
	if err != nil {
		t.Fatal("the voter does not hold the key of the original certificate", err)
	}
	if _, err := certstore.Open(v, key); err != nil {
		clear(key)
		t.Fatal("the voter's key cannot open the original certificate", err)
	}
	clear(key)
	// node-b sealed the upload and is no holder (no voter, no placement): a
	// voter refuses its request, and its own transient box does not make it one.
	voter, ok := b.Mesh.Peer(sfcp.Identity(a.Identity.Public))
	if !ok {
		t.Fatal("voter is not pinned by the follower")
	}
	conn, err := b.Mesh.Dial(ctx, voter)
	if err != nil {
		t.Fatal(err)
	}
	pull := func(q certKeyPull) error {
		raw, _ := json.Marshal(certificateRequest{KeyPull: &q})
		body, err := conn.FetchCertificateMaterial(ctx, raw)
		clear(body)
		return err
	}
	good := certKeyPull{Schema: 1, Cluster: p.Cluster, Item: item}
	if pull(good) == nil {
		t.Fatal("a node that is not a holder obtained a certificate key")
	}
	for _, mode := range []string{"cluster", "schema", "kind", "unknown-certificate"} {
		bad := good
		switch mode {
		case "cluster":
			bad.Cluster[0] ^= 1
		case "schema":
			bad.Schema = 2
		case "kind":
			bad.Item.Kind = "vault-value"
		case "unknown-certificate":
			bad.Item = certKeyItem(certstore.ID{1, 2, 3})
		}
		if pull(bad) == nil {
			t.Fatal("a changed key request was admitted", mode)
		}
	}
}
