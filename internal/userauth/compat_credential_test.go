// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// engineLedger is the builtin store on a one-node engine, as the runtime's
// builtinLedger writes it: signed store reports through Raft.
type engineLedger struct {
	e      *cluster.Engine
	policy control.Policy
	self   *identity.Identity
}

func (l engineLedger) Cluster() [32]byte { return l.policy.Cluster }
func (l engineLedger) Self() [32]byte    { return l.self.Public }
func (l engineLedger) Ready() bool       { return true }
func (l engineLedger) HandOver(_ context.Context, r credentials.BuiltinRecord, key []byte) error {
	engineLedgerKeys.Store(r.ID, bytes.Clone(key))
	engineLedgerPayloads.Store(r.Digest, bytes.Clone(r.Sealed))
	return nil
}
func (l engineLedger) Payload(_ context.Context, r credentials.BuiltinRecord) ([]byte, error) {
	b, ok := engineLedgerPayloads.Load(r.Digest)
	if !ok {
		return nil, credentials.ErrDenied
	}
	return bytes.Clone(b.([]byte)), nil
}
func (engineLedger) Lost(context.Context, credentials.BuiltinRecord) bool { return false }

func (l engineLedger) OpenKey(_ context.Context, r credentials.BuiltinRecord) ([]byte, error) {
	k, ok := engineLedgerKeys.Load(r.ID)
	if !ok {
		return nil, credentials.ErrDenied
	}
	return bytes.Clone(k.([]byte)), nil
}

// engineLedgerKeys stands for the voters' boxes of the records' data keys.
var engineLedgerKeys, engineLedgerPayloads sync.Map

func (l engineLedger) Record(ctx context.Context, id string) (credentials.BuiltinRecord, bool, error) {
	view, err := l.e.Read(ctx, true)
	if err != nil {
		return credentials.BuiltinRecord{}, false, err
	}
	return l.policy.BuiltinCredential(view.State, id)
}
func (l engineLedger) submit(ctx context.Context, action string, record *credentials.BuiltinRecord, id string) error {
	view, err := l.e.Read(ctx, true)
	if err != nil {
		return err
	}
	report := control.CredentialStoreReport{Schema: 1, Cluster: l.policy.Cluster, Reporter: l.self.Public, RootRevision: view.State.Object(control.CredentialsKey).Revision, Epoch: view.State.ModuleEpoch(), At: uint64(time.Now().Unix()), Action: action, Record: record, ID: id}
	report.Signature = ed25519.Sign(l.self.Private, control.CredentialStoreBytes(report))
	cmd, err := report.Command()
	if err != nil {
		return err
	}
	committed, err := l.e.Submit(ctx, cmd)
	if err != nil || committed.Result.Code != state.Applied {
		return credentials.ErrDenied
	}
	return nil
}
func (l engineLedger) Put(ctx context.Context, r credentials.BuiltinRecord) error {
	return l.submit(ctx, "put", &r, "")
}
func (l engineLedger) Consume(ctx context.Context, id string) error {
	return l.submit(ctx, "consume", nil, id)
}

// A member sets its own compat password through a voter and the signed
// set-compat-password; the password never enters Raft, the account's
// session survives it, and the builtin check opens it.
func TestCompatPasswordStageAndSetActualRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	key := func() *identity.Identity {
		t.Helper()
		k, err := identity.Ephemeral()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { clear(k.Private) })
		return k
	}
	node, admin, alice, client := key(), key(), key(), key()
	clusterID := [32]byte{216}
	peer := sfcp.Peer{ID: "node-a", Policy: sfcp.Policy{Key: sfcp.Identity(node.Public), Member: true, Read: true, Respond: true}}
	server, err := sfcp.NewTransportWithPurposeLookup(node, clusterID, func(k sfcp.Identity, purpose sfcp.Purpose) (sfcp.Peer, bool) {
		if k == peer.Key {
			return peer, true
		}
		if purpose == sfcp.Handshake || purpose == sfcp.User || purpose == 0 {
			return sfcp.Peer{ID: "user-client", Policy: sfcp.Policy{Key: k, UserAuth: true}}, true
		}
		return peer, k == peer.Key
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	peer.Endpoint = server.Addr().String()
	policy := control.Policy{Cluster: clusterID, BootstrapKey: admin.Public, TrustRoot: node.Public, Genesis: config.Peer{ID: peer.ID, Key: hex.EncodeToString(node.Public[:]), Endpoint: peer.Endpoint, Voter: true}}
	root := t.TempDir()
	e, err := cluster.Open(cluster.Options{ID: peer.ID, Root: filepath.Join(root, "node-db"), Admin: admin.Actor(), Cluster: clusterID, Mesh: server, Bootstrap: true,
		Servers: []raft.Server{{ID: raft.ServerID(peer.ID), Address: raft.ServerAddress(peer.Endpoint), Suffrage: raft.Voter}}, Resolve: func(id raft.ServerID, _ raft.ServerAddress) (sfcp.Peer, bool) { return peer, string(id) == peer.ID },
		ModuleID: policy.ID(), Validate: policy.ValidateManaged, Reduce: policy.Reduce, AdmitModule: policy.AdmitModule, AdmitMutation: policy.AdmitAppMutation, AdmitModulePatch: policy.AdmitAppPatch})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.ServeManagement(); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err = e.Read(ctx, true); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	backend, err := credentials.NewBackends(engineLedger{e: e, policy: policy, self: node}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = (Service{Engine: e, Mesh: server, Self: node, Policy: policy, Credentials: backend}).Serve(); err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(client, clusterID, func(k sfcp.Identity) (sfcp.Peer, bool) { return peer, k == peer.Key })
	if err != nil {
		t.Fatal(err)
	}
	defer mesh.Close()
	c := Client{Mesh: mesh, Self: client, Cluster: clusterID, Peers: []sfcp.Peer{peer}}
	if _, err = c.Enroll(ctx, peer, control.Enrollment{Schema: 1, RequestID: "compat-enroll", User: access.User{ID: "admin", Username: "admin", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: admin.Public, Enabled: true}}}}, admin.Private); err != nil {
		t.Fatal(err)
	}
	adminSession, err := c.Login(ctx, peer, "admin", admin.Private)
	if err != nil {
		t.Fatal(err)
	}
	sequence := 0
	apply := func(session access.Session, action string, expected uint64, payload any, want state.Code) {
		t.Helper()
		sequence++
		raw, err := control.ChangeBytes(action, session.User, expected, payload)
		if err != nil {
			t.Fatal(err)
		}
		var change control.Change
		if json.Unmarshal(raw, &change) != nil {
			t.Fatal("change encoding")
		}
		op, err := c.Prepare(ctx, peer, session, fmt.Sprintf("compat-%d", sequence), change)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := c.Operation(ctx, peer, op, false)
		if err != nil || reply.Result == nil || reply.Result.Code != want {
			t.Fatal(action, reply.Result, err)
		}
		if bytes.Contains(control.OperationBytes(op), []byte("alice-docker-pw")) {
			t.Fatal("password entered Raft intent")
		}
	}
	apply(adminSession, "create-tenant", 0, control.TenantID{ID: "web"}, state.Applied)
	apply(adminSession, "put-user", 0, access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: alice.Public, Enabled: true}}}, state.Applied)
	apply(adminSession, "set-membership", 0, access.Membership{Tenant: "web", User: "alice", Role: access.Viewer, Enabled: true}, state.Applied)
	aliceSession, err := c.Login(ctx, peer, "alice", alice.Private)
	if err != nil {
		t.Fatal(err)
	}
	account, err := c.UserCredentials(ctx, peer, adminSession, "alice")
	if err != nil {
		t.Fatal(err)
	}
	r := credentials.CompatRequest{Schema: 1, Cluster: clusterID, Owner: node.Public, Operation: [32]byte{9}, User: "alice", Username: "alice", Credential: "docker", ExpectedUserRevision: account.Revision, At: time.Now().Unix(), Purposes: []string{"registry"}, Tenants: []string{"web"}}
	password := []byte("alice-docker-pw")
	if _, err = c.StageCompatPassword(ctx, peer, aliceSession, r, []byte("sfr_token-like")); err == nil {
		t.Fatal("a token-shaped password")
	}
	if _, err = c.ObserveCompatPassword(ctx, peer, aliceSession, r); err == nil {
		t.Fatal("observed before the stage")
	}
	// Another account cannot stage alice's.
	if _, err = c.StageCompatPassword(ctx, peer, adminSession, r, password); err == nil {
		t.Fatal("staged for another account")
	}
	fact, err := c.StageCompatPassword(ctx, peer, aliceSession, r, password)
	if err != nil {
		t.Fatal("stage", err)
	}
	again, err := c.ObserveCompatPassword(ctx, peer, aliceSession, r)
	if err != nil || !again.Request.Equal(r) {
		t.Fatal("observe", err)
	}
	apply(aliceSession, control.SetCompatPasswordAction, r.ExpectedUserRevision, fact, state.Applied)
	if _, err = c.Whoami(ctx, peer, aliceSession); err != nil {
		t.Fatal("the compat password ended alice's session", err)
	}
	view, err := e.Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := state.Encode(view.State)
	if err != nil || bytes.Contains(encoded, password) {
		t.Fatal("password in state", err)
	}
	catalog, err := policy.Catalog(view.State)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := catalog.User("alice")
	v, ok := u.CompatPassword("registry")
	if !ok {
		t.Fatal("not installed")
	}
	if err = backend.VerifyCompat(ctx, clusterID, u, v, password, "registry-test", time.Now()); err != nil {
		t.Fatal("check", err)
	}
	if err = backend.VerifyCompat(ctx, clusterID, u, v, []byte("not-the-password"), "registry-test", time.Now()); !errors.Is(err, credentials.ErrDenied) {
		t.Fatal("wrong password", err)
	}
	// The compat password never logs in to the cluster.
	if _, err = c.LoginCredential(ctx, peer, "alice", access.Password, "docker", password); err == nil {
		t.Fatal("compat password logged in")
	}
	// The administrator revokes it.
	account, _ = c.UserCredentials(ctx, peer, adminSession, "alice")
	apply(adminSession, control.DeleteCompatCredentialAction, account.Revision, access.CompatCredentialDelete{User: "alice", Credential: "docker"}, state.Applied)
}
