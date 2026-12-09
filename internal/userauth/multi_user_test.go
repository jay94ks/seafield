// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"

	"github.com/hashicorp/raft"
)

// Real protected credential material/KDF, pinned TLS provider SDK, Raft/bbolt
// and User handler. The provider's HTTP service is a finite test fixture; it
// is not a claim of deploying Vault, UI, Docker or a managed member cluster.
func TestMultiUserPasswordIdleRebindAndSelfCredentialActualRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "sfc-rq2-auth-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	newKey := func() *identity.Identity {
		t.Helper()
		key, err := identity.Ephemeral()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { clear(key.Private) })
		return key
	}
	node, admin, web, browser := newKey(), newKey(), newKey(), newKey()
	clusterID := [32]byte{202}
	peer := sfcp.Peer{ID: "node", Policy: sfcp.Policy{Key: sfcp.Identity(node.Public), Member: true, Read: true, Respond: true}}
	lookup := func(k sfcp.Identity) (sfcp.Peer, bool) {
		if k == sfcp.Identity(web.Public) {
			return sfcp.Peer{ID: "web", Policy: sfcp.Policy{Key: k, UserAuth: true}}, true
		}
		return peer, k == peer.Key
	}
	server, err := sfcp.NewTransport(node, clusterID, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	peer.Endpoint = server.Addr().String()
	policy := control.Policy{Cluster: clusterID, BootstrapKey: admin.Public, Issuers: [][32]byte{node.Public}, TrustRoot: node.Public, Genesis: config.Peer{ID: "node", Key: node.Actor(), Endpoint: peer.Endpoint, Voter: true}}
	e, err := cluster.Open(cluster.Options{ID: "node", Root: filepath.Join(root, "db"), Admin: admin.Actor(), Cluster: clusterID, Mesh: server, Bootstrap: true,
		Servers: []raft.Server{{ID: "node", Address: raft.ServerAddress(peer.Endpoint), Suffrage: raft.Voter}}, Resolve: func(id raft.ServerID, _ raft.ServerAddress) (sfcp.Peer, bool) { return peer, id == "node" }, ModuleID: policy.ID(), Validate: policy.Validate, Reduce: policy.Reduce, AdmitModule: policy.AdmitModule, TrackConfiguration: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for {
		if _, err := e.Read(ctx, true); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	sequence := 0
	install := func(action string, expected uint64, payload any) {
		t.Helper()
		principal := "operator"
		if action == "enroll" {
			principal = ""
		}
		raw, err := control.ChangeBytes(action, principal, expected, payload)
		if err != nil {
			t.Fatal(err)
		}
		view, err := e.Read(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		sequence++
		result, err := e.Submit(ctx, state.Command{Kind: state.Module, Actor: admin.Actor(), Epoch: 1, RequestID: fmt.Sprintf("rq2-install-%d", sequence), Key: control.CatalogKey, Expected: view.State.Object(control.CatalogKey).Revision, Value: string(raw)})
		if err != nil || result.Result.Code != state.Applied {
			t.Fatal("installation", action, result.Result, err)
		}
	}
	install("enroll", 0, access.User{ID: "operator", Username: "operator", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: admin.Public, Enabled: true}}})
	password := []byte("rq2-test-password-never-logged")
	defer clear(password)
	readToken := []byte(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{83}, 32)))
	defer clear(readToken)
	materials := map[string]string{}
	for _, name := range []string{"alice", "bob", "carol", "failed"} {
		ref := "vault/system/system/credentials/" + name + "/password@1"
		material, err := credentials.NewPassword(clusterID, name, "password", ref, password, bytes.Repeat([]byte{31}, 16), identity.PasswordCost{Memory: 8 * 1024, Iterations: 1, Threads: 1})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := material.ProtectedBytes()
		if err != nil {
			t.Fatal(err)
		}
		materials["/v1/kv/data/system/credentials/"+name+"/password"] = string(raw)
		clear(raw)
		material.Destroy()
		account := access.User{ID: name, Username: name, Enabled: true, Credentials: []access.Credential{{ID: "password", Method: access.Password, VerifierRef: ref, Enabled: true}}}
		if name == "bob" || name == "carol" {
			tokenRef := "vault/system/system/credentials/" + name + "/token@1"
			tokenID, tokenAction := "readonly", access.Read
			if name == "carol" {
				tokenID, tokenAction = "own-key", access.ManageCredentials
			}
			material, err := credentials.NewToken(clusterID, name, tokenID, tokenRef, readToken, time.Now().Unix()+3600, []access.Scope{{Tenant: "*", Actions: []access.Action{tokenAction}}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := material.ProtectedBytes()
			if err != nil {
				t.Fatal(err)
			}
			materials["/v1/kv/data/system/credentials/"+name+"/token"] = string(raw)
			clear(raw)
			material.Destroy()
			account.Credentials = append(account.Credentials, access.Credential{ID: tokenID, Method: access.Token, VerifierRef: tokenRef, Enabled: true})
		}
		install("put-user", 0, account)
		if name != "failed" {
			install("create-tenant", 0, control.TenantID{ID: name})
			install("set-membership", 0, access.Membership{Tenant: name, User: name, Role: access.Manager, Enabled: true})
		}
	}
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, ok := materials[r.URL.Path]
		if !ok || r.Method != "GET" || r.URL.Query().Get("version") != "1" || r.Header.Get("X-Vault-Token") != "installed-test-only-token" {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": map[string]any{"credential": raw}, "metadata": map[string]any{"version": 1, "destroyed": false, "deletion_time": ""}}})
	}))
	defer provider.Close()
	roots := x509.NewCertPool()
	roots.AddCert(provider.Certificate())
	backend, err := credentials.NewBackend(secrets.VaultProfile{ID: "system", Address: provider.URL, Mount: "kv", Prefix: "system/credentials", Token: "installed-test-only-token", Roots: roots, Timeout: time.Second, MaxBytes: 128 << 10})
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	svc := Service{Engine: e, Mesh: server, Self: node, Policy: policy, Credentials: backend}
	logins := openLoginRecords(t, root)
	svc.LoginRecorder = func(r loginlog.Record) {
		if err := logins.Add(r, time.Now()); err != nil {
			t.Error("login record", err)
		}
	}
	svc.LoginRecords = func(_ context.Context, _ cluster.View, s access.Session, q loginlog.Query) (loginlog.Page, error) {
		if q.User != s.User {
			t.Error("login records for another user", q.User)
		}
		return logins.Page(q, time.Now())
	}
	if err = svc.Serve(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "sfcdp.sock")
	if err = server.ListenUnix(socket); err != nil {
		t.Fatal(err)
	}
	target := peer
	target.Endpoint = "unix://" + socket
	newMesh := func(target sfcp.Peer) *sfcp.Transport {
		t.Helper()
		m, err := sfcp.NewTransport(web, clusterID, func(k sfcp.Identity) (sfcp.Peer, bool) { return target, k == target.Key })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		return m
	}
	c := Client{Self: web, Cluster: clusterID, Peers: []sfcp.Peer{target}, Mesh: newMesh(target)}
	// Username rejection must not drain the shared UID/global source bucket.
	for range 5 {
		if _, err = c.LoginCredential(ctx, target, "failed", access.Password, "password", []byte("wrong")); err == nil {
			t.Fatal("wrong password accepted")
		}
	}
	for range 25 {
		if _, err = c.LoginCredential(ctx, target, "failed", access.Password, "password", []byte("wrong")); err == nil {
			t.Fatal("failed user's rate cap bypassed")
		}
	}
	// The failed user's wrong passwords are kept for that account only, the
	// throttled ones as their own coalesced row.
	failed, err := logins.Page(loginlog.Query{User: "failed", Limit: 10}, time.Now())
	if err != nil || len(failed.Items) != 2 || failed.Items[0].Reason != "throttled" || failed.Items[1].Reason != "denied" || failed.Items[1].Count != 5 || failed.Items[0].Count != 25 {
		t.Fatalf("failed user's records = %+v: %v", failed, err)
	}
	sessions := map[string]access.Session{}
	clients := map[string]Client{}
	for _, name := range []string{"alice", "bob", "carol"} {
		caller := c
		caller.Mesh = newMesh(target)
		s, err := caller.LoginCredential(WithLoginClient(ctx, loginlog.Client{Client: "test " + name, Address: "203.0.113.7"}), target, name, access.Password, "password", password)
		if err != nil {
			t.Fatal("other user's password login blocked", name, err)
		}
		page, budget, err := caller.LoginRecords(ctx, target, s, "", 10)
		if err != nil || len(page.Items) != 1 || !page.Items[0].OK || page.Items[0].Session != s.ID || page.Items[0].Client.Client != "test "+name || budget == nil || budget.Max != 5 || budget.Left != 4 {
			t.Fatalf("%s login records = %+v budget %+v: %v", name, page, budget, err)
		}
		if open, err := caller.OwnSessions(ctx, target, s); err != nil || len(open.Items) != 1 || open.Items[0].Session != s.ID {
			t.Fatalf("%s open sessions = %+v: %v", name, open, err)
		}
		sessions[name] = s
		clients[name] = caller
	}
	var writes sync.Mutex
	var workers sync.WaitGroup
	errs := make(chan error, 3)
	for _, name := range []string{"alice", "bob", "carol"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			s := sessions[name]
			caller := clients[name]
			listed, err := caller.Tenants(ctx, target, s)
			if err != nil || len(listed.Tenants) != 1 || listed.Tenants[0].ID != name {
				errs <- fmt.Errorf("multi-user query %s: %w", name, err)
				return
			}
			// Root CAS serializes independent signed changes; identity/session are
			// simultaneously live on the same client, never selected from a cache.
			writes.Lock()
			defer writes.Unlock()
			raw, _ := json.Marshal(control.TrustChange{Tenant: name, Add: []access.TrustRule{{Registry: "docker.io", Repository: "library/php"}}})
			op, err := caller.Prepare(ctx, target, s, "trust-"+name, control.Change{Schema: 1, Action: "set-trust", Principal: name, Expected: listed.Tenants[0].Revision, Payload: raw})
			var r api.OperationReply
			if err == nil {
				r, err = caller.Operation(ctx, target, op, false)
			}
			if err != nil || r.Result == nil || r.Result.Code != state.Applied {
				errs <- fmt.Errorf("multi-user submit %s: code=%s error=%v", name, r.Code, err)
				return
			}
		}()
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		return
	}
	// The signing computer's clock may be a few seconds ahead of the
	// leader's: a submit signed within access.ClockSkewDefaultSeconds ahead is
	// accepted, one further ahead is still refused before anything is
	// submitted.
	for _, ahead := range []int64{access.ClockSkewDefaultSeconds + 30, access.ClockSkewDefaultSeconds / 2} {
		caller, s := clients["alice"], sessions["alice"]
		listed, err := caller.Tenants(ctx, target, s)
		if err != nil || len(listed.Tenants) != 1 {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(control.TrustChange{Tenant: "alice", Add: []access.TrustRule{{Registry: "docker.io", Repository: fmt.Sprintf("library/skew-%d", ahead)}}})
		op, err := caller.Prepare(ctx, target, s, fmt.Sprintf("skew-%d", ahead), control.Change{Schema: 1, Action: "set-trust", Principal: "alice", Expected: listed.Tenants[0].Revision, Payload: raw})
		if err != nil {
			t.Fatal(err)
		}
		op.At = time.Now().Unix() + ahead
		op.Signature = ed25519.Sign(caller.Self.Private, control.OperationBytes(op))
		r, err := caller.Operation(ctx, target, op, false)
		var remote *Error
		if ahead > access.ClockSkewDefaultSeconds {
			if !errors.As(err, &remote) || remote.Code != "denied" {
				t.Fatalf("submit signed %ds ahead: %+v %v", ahead, r, err)
			}
			// The reply says why: the signing clock is ahead, and by how much.
			if remote.Refusal == nil || remote.Refusal.Code != api.RefuseClockSkew || remote.Refusal.Skew < (ahead-5)*1000 || !strings.Contains(err.Error(), "clock skew") || !strings.Contains(err.Error(), "the cluster allows 60s") {
				t.Fatalf("submit signed %ds ahead: refusal %+v (%v)", ahead, remote.Refusal, err)
			}
			if kept, _ := RecentRefusals().After(0); len(kept) == 0 || kept[len(kept)-1].Actor != "alice" || kept[len(kept)-1].Code != "denied" {
				t.Fatalf("refusal ring: %+v", kept)
			}
		} else if err != nil || r.Result == nil || r.Result.Code != state.Applied {
			t.Fatalf("submit signed %ds ahead: %+v %v", ahead, r, err)
		}
	}
	c = clients["alice"]
	session := sessions["alice"]
	original, _ := json.Marshal(session)
	conn, err := c.Mesh.Dial(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	oldChallenge := conn.PeerChallenge()
	// This is an actual 61-second idle interval, longer than Unix cache/server
	// 30s reclamation, with no ping/password/credential replay.
	t.Log("three users logged in, queried and submitted; beginning 61s credential-free idle")
	timer := time.NewTimer(61 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-timer.C:
	}
	self, err := c.MyCredentials(ctx, target, session)
	if err != nil || self.ID != "alice" {
		t.Fatal("original password session after idle", err)
	}
	conn, err = c.Mesh.Dial(ctx, target)
	if err != nil || conn.PeerChallenge() == oldChallenge {
		t.Fatal("idle did not change connection challenge", err)
	}
	after, _ := json.Marshal(session)
	if !bytes.Equal(original, after) {
		t.Fatal("idle changed session/scope/expiry")
	}
	// The exact same proof key also works on a new QUIC transport, without
	// browser account signing or password. Expiry/issuer are not extended.
	remote := c
	remote.Mesh = newMesh(peer)
	remote.Peers = []sfcp.Peer{peer}
	if _, err = remote.MyCredentials(ctx, peer, session); err != nil {
		t.Fatal("original session on fresh network connection", err)
	}
	mutate := func(s access.Session, id, action string, expected uint64, payload any) api.OperationReply {
		t.Helper()
		raw, _ := json.Marshal(payload)
		op, err := c.Prepare(ctx, target, s, id, control.Change{Schema: 1, Action: action, Principal: s.User, Expected: expected, Payload: raw})
		if err != nil {
			t.Fatal("prepare", action, err)
		}
		r, err := c.Operation(ctx, target, op, false)
		if err != nil {
			t.Fatal("submit", action, err)
		}
		return r
	}
	revokedID := session.ID
	if r := mutate(session, "revoke-idle-original", "revoke-session", session.AccountRevision, control.SessionRevocation{User: session.User, Session: session.ID}); r.Result == nil || r.Result.Code != state.Applied {
		t.Fatal("revoke exact idle session", r.Code)
	}
	if _, err = c.MyCredentials(ctx, target, session); err == nil {
		t.Fatal("revoked idle session survived Unix request")
	}
	if _, err = remote.MyCredentials(ctx, peer, session); err == nil {
		t.Fatal("revoked idle session rebound on QUIC")
	}
	session, err = c.LoginCredential(ctx, target, "alice", access.Password, "password", password)
	if err != nil {
		t.Fatal("fresh login after original session revoke", err)
	}
	if open, err := c.OwnSessions(ctx, target, session); err != nil || len(open.Items) == 0 || slices.ContainsFunc(open.Items, func(r loginlog.Record) bool { return r.Session == revokedID }) {
		t.Fatalf("open sessions after revoke = %+v: %v", open, err)
	}
	// Cross-user mutation fails even though the client TLS key is shared.
	addition, err := c.NewCredentialAddition(session, session.AccountRevision, "browser", "local browser", browser.Private)
	if err != nil {
		t.Fatal(err)
	}
	wrong := addition
	wrong.User = "bob"
	wrong.Proof = ed25519.Sign(browser.Private, access.CredentialAdditionBytes(clusterID, session.AccountRevision, wrong))

	if r := mutate(session, "wrong-user", "add-credential", session.AccountRevision, wrong); r.Result == nil || r.Result.Code != state.Forbidden {
		t.Fatal("cross-user credential change", r.Code)
	}
	// A valid signed but read-only token ceiling cannot mint a login key.
	narrow, err := c.LoginCredential(ctx, target, "bob", access.Token, "readonly", readToken)
	if err != nil {
		t.Fatal("actual restricted token login", err)
	}
	limited, err := c.NewCredentialAddition(narrow, narrow.AccountRevision, "forbidden-browser", "", browser.Private)
	if err != nil {
		t.Fatal(err)
	}
	if r := mutate(narrow, "read-only", "add-credential", narrow.AccountRevision, limited); r.Result == nil || r.Result.Code != state.Forbidden {
		t.Fatal("read-only grant minted a login key", r.Code)
	}
	if r := mutate(session, "own-browser", "add-credential", session.AccountRevision, addition); r.Result == nil || r.Result.Code != state.Applied {
		t.Fatal("own browser key", r.Code)
	}
	// Every member has account-credential-revisions-v1, so this first
	// catalog change turned it on: adding a key ends no other session.
	if _, err = c.MyCredentials(ctx, target, session); err != nil {
		t.Fatal("adding a key ended another credential's session", err)
	}
	renewed, err := c.RenewSession(ctx, target, session, 0)
	if err != nil || renewed.ID == session.ID || renewed.AuthAt != session.AuthAt || renewed.AuthAt == 0 || renewed.Credential != "password" || renewed.ExpiresAt-renewed.IssuedAt != access.MaxSessionSeconds {
		t.Fatalf("password session renew %+v: %v", renewed, err)
	}
	// A renewed session renews again: the chain keeps its first login time.
	if again, err := c.RenewSession(ctx, target, renewed, 0); err != nil || again.AuthAt != session.AuthAt {
		t.Fatal("renewing a renewed session", err)
	}
	keyToken, err := c.LoginCredential(ctx, target, "carol", access.Token, "own-key", readToken)
	if err != nil {
		t.Fatal("credential-scoped token login", err)
	}
	tokenAddition, err := c.NewCredentialAddition(keyToken, keyToken.AccountRevision, "token-browser", "token login", browser.Private)
	if err != nil {
		t.Fatal(err)
	}
	if r := mutate(keyToken, "token-own-browser", "add-credential", keyToken.AccountRevision, tokenAddition); r.Result == nil || r.Result.Code != state.Applied {
		t.Fatal("token first browser key", r.Code)
	}
	// A token session renews into a new one for the same token, keeping
	// its login time and token expiry, never past RenewLimit.
	renewedToken, err := c.RenewSession(ctx, target, keyToken, 120)
	if err != nil || renewedToken.AuthAt == 0 || renewedToken.AuthAt != keyToken.AuthAt || renewedToken.CredentialExpiresAt != keyToken.CredentialExpiresAt || renewedToken.ExpiresAt-renewedToken.IssuedAt > 120 || renewedToken.ExpiresAt > access.RenewLimit(keyToken, access.DefaultRefreshSeconds) {
		t.Fatalf("token session renew %+v: %v", renewedToken, err)
	}
	if _, err = c.MyCredentials(ctx, target, renewedToken); err != nil {
		t.Fatal("renewed token session", err)
	}

	keySession, err := c.Login(ctx, target, "alice", browser.Private)
	if err != nil {
		t.Fatal("new browser credential login", err)
	}
	owned, err := c.MyCredentials(ctx, target, keySession)
	if err != nil || owned.ID != "alice" || keySession.AccountRevision != session.AccountRevision || owned.Revision <= session.AccountRevision || keySession.CredentialRevision != owned.Revision {
		t.Fatal("REQ-26 own account revision after key addition", err)
	}
	// A private-key session logs in again with its key instead.
	if _, err = c.RenewSession(ctx, target, keySession, 0); err == nil {
		t.Fatal("a private-key session was renewed")
	}
	foundBrowser := false
	for _, credential := range owned.Credentials {
		foundBrowser = foundBrowser || credential.ID == "browser" && credential.Enabled && credential.PublicKey == browser.Public
	}
	if !foundBrowser {
		t.Fatal("REQ-26 own public list omitted the newly registered key")
	}
	if r := mutate(keySession, "disable-browser", "disable-credential", owned.Revision, access.CredentialDisable{User: "alice", Credential: "browser"}); r.Result == nil || r.Result.Code != state.Applied {
		t.Fatal("self disable", r.Code)
	}
	if _, err = c.MyCredentials(ctx, target, keySession); err == nil {
		t.Fatal("self-disabled credential retained a session")
	}
	var refusal *Error
	if _, err = c.Login(ctx, target, "alice", browser.Private); !errors.As(err, &refusal) || refusal.Code != "credential-suspended" {
		t.Fatal("disabled browser key logged in or was not refused with its reason", err)
	}
	fresh, err := c.LoginCredential(ctx, target, "alice", access.Password, "password", password)
	if err != nil {
		t.Fatal("remaining password credential lost", err)
	}
	info, err := c.MyCredentials(ctx, target, fresh)
	if err != nil || len(info.Credentials) == 0 || info.Credentials[0].ID == "" {
		t.Fatal("own public credentials", err)
	}
	encoded, _ := json.Marshal(info)
	if strings.Contains(string(encoded), "VerifierRef") || strings.Contains(string(encoded), string(password)) {
		t.Fatal("credential metadata leaked")
	}
	// Self logout uses the existing accepted operation contract; the next
	// query with the same key and new or old connection is immediately denied.
	if r := mutate(fresh, "revoke-original", "revoke-session", fresh.AccountRevision, control.SessionRevocation{User: fresh.User, Session: fresh.ID}); r.Result == nil || r.Result.Code != state.Applied {
		t.Fatal("self revoke", r.Code)
	}
	if _, err = remote.MyCredentials(ctx, peer, fresh); err == nil {
		t.Fatal("revoked session rebound on another connection")
	}
	if _, err = c.RenewSession(ctx, target, fresh, 0); !errors.As(err, &refusal) || refusal.Code != "denied" {
		t.Fatal("a revoked session was renewed", err)
	}
	// A token's expiry lives in its vault material; no catalog change
	// edits it. A new expiry is a new token: the old credential is turned
	// off (its revision moves) and another issued, so the old session no
	// longer renews, with the reason (renewal carries CredentialExpiresAt
	// instead of opening the vault).
	if _, err = c.RenewSession(ctx, target, narrow, 0); err != nil {
		t.Fatal("token session renew before the token changed", err)
	}
	view, err := e.Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	current, err := policy.Catalog(view.State)
	if err != nil {
		t.Fatal(err)
	}
	bob, _ := current.User("bob")
	install("disable-credential", bob.Revision, access.CredentialDisable{User: "bob", Credential: "readonly"})
	if _, err = c.RenewSession(ctx, target, narrow, 0); !errors.As(err, &refusal) || refusal.Code != "credential-suspended" {
		t.Fatal("a session of a replaced token was renewed or not refused with its reason", err)
	}
}

func openLoginRecords(t *testing.T, root string) *loginlog.Store {
	t.Helper()
	db, err := storage.Open(filepath.Join(root, "logins.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s, err := loginlog.Open(db, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
