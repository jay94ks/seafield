// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
)

// testdata/retained-namespace.json is the real deployment output of a deploy,
// a down and a retirement of an app with an sfc.vault declaration (regenerate:
// SFC_WRITE_GOLDEN=1 go test ./internal/deployment -run TestWriteRetainedNamespaceGolden).
// Its inventory is decoded and validated by the production code, receipts
// included.
// retainedGolden mirrors deployment's RetainedNamespaceGolden (a test type
// there).
type retainedGolden struct {
	Cluster      [32]byte
	Tenant, App  string
	Inventory    []byte
	NamespaceKey string
	Namespace    state.Command
}

func retainedNamespaceFixture(t *testing.T) (Policy, state.State, Apps, access.Catalog, retainedGolden, func(s state.State, id string, withFeature bool, expected uint64, payload any) state.Command) {
	t.Helper()
	var golden retainedGolden
	raw, err := os.ReadFile("testdata/retained-namespace.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{101}, 32))
	var key [32]byte
	copy(key[:], private.Public().(ed25519.PublicKey))
	p := Policy{Cluster: golden.Cluster, BootstrapKey: key, TrustRoot: key, Issuers: [][32]byte{key}, Genesis: config.Peer{ID: "source", Name: "source", Key: hex.EncodeToString(key[:]), Endpoint: "127.0.0.1:7443", Voter: true}}
	c, err := access.New(key)
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.Enroll(key, access.User{ID: "admin", Username: "admin", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: key, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.CreateTenant("admin", "tenant", 0)
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := c.User("admin")
	session := access.Session{Schema: 1, ID: "session", Cluster: p.Cluster, User: "admin", Credential: "key", AccountRevision: c.AuthRevision(admin), CredentialRevision: c.SessionCredentialRevision(admin.Credentials[0]), Key: key, Issuer: key, IssuerEpoch: 1, IssuedAt: 1, ExpiresAt: 100, Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.ManageCluster, access.Deploy}}}}
	session.Signature = ed25519.Sign(private, access.SessionBytes(session))
	makeOperation := func(id, action string, expected uint64, payload any) UserOperation {
		raw, _ := json.Marshal(payload)
		op := UserOperation{Schema: 1, Session: session, At: 2, Epoch: 1, RequestID: id, Change: Change{Schema: 1, Principal: "admin", Action: action, Expected: expected, Payload: raw}}
		op.Signature = ed25519.Sign(private, OperationBytes(op))
		return op
	}
	origin := makeOperation("begin", "begin-app", 0, AppBegin{Tenant: golden.Tenant, App: golden.App, Deployment: "deploy", Operation: "operation"})
	down := makeOperation("down", "down-app", 1, AppDown{Tenant: golden.Tenant, App: golden.App, Operation: "stop"})
	i, err := deployment.DecodeInventory(golden.Inventory)
	if err != nil {
		t.Fatal("decode", err)
	}
	b, _ := deployment.NewBindings(p.Cluster)
	a := Apps{entries: map[string]appEntry{appKey(golden.Tenant, golden.App): {Inventory: i, Origin: origin, Down: &down}}, bindings: b}
	s, err := state.New(golden.Namespace.Actor)
	if err != nil {
		t.Fatal(err)
	}
	s, result0, err := state.Apply(s, s.Index()+1, golden.Namespace)
	if err != nil || result0.Code != state.Applied {
		t.Fatal("namespace command", result0, err)
	}
	for _, root := range []string{CatalogKey, AppsKey} {
		writes, code := p.checkpoint(s, c)
		if code != state.Applied {
			t.Fatal(code)
		}
		if root == AppsKey {
			var code state.Code
			writes, code = p.appsCheckpoint(s, a)
			if code != state.Applied {
				t.Fatal("checkpoint", code)
			}
		}
		var result state.Result
		s, result, err = state.ApplyReduced(s, s.Index()+1, state.Command{Kind: state.Module, Actor: golden.Namespace.Actor, Epoch: 1, RequestID: root, Key: root, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil || result.Code != state.Applied {
			t.Fatal(result, err)
		}
	}
	a, err = p.Apps(s)
	if err != nil {
		t.Fatalf("apps %#v", err)
	}
	sign := func(s state.State, id string, withFeature bool, expected uint64, payload any) state.Command {
		t.Helper()
		raw, err := ChangeBytes("delete-app", "admin", expected, payload)
		if err != nil {
			t.Fatal(err)
		}
		var change Change
		if err = json.Unmarshal(raw, &change); err != nil {
			t.Fatal(err)
		}
		op := UserOperation{Schema: 1, Session: session, At: 11, Epoch: s.ModuleEpoch(), RequestID: id, RootRevision: s.Object(AppsKey).Revision, Change: change}
		op.Signature = ed25519.Sign(private, OperationBytes(op))
		command, err := op.SignedCommand()
		if err != nil {
			t.Fatal(err)
		}
		if withFeature {
			if command.Features, err = commandFeatures(op); err != nil {
				t.Fatal(err)
			}
		}
		return command
	}
	return p, s, a, c, golden, sign
}

func applyDelete(t *testing.T, s state.State, p Policy, command state.Command) (state.State, state.Result) {
	t.Helper()
	next, result, err := state.ApplyTransactional(s, s.Index()+1, command, p.ValidateManaged, p.Reduce, p.AdmitModule, p.AdmitAppMutation, p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	return next, result
}

// The app's own namespace record goes with the app, through the admitted
// patch, the validator and a checkpoint round trip; nothing else moves.
func TestAppDeleteRemovesRetainedNamespaceRecord(t *testing.T) {
	p, s, a, _, golden, sign := retainedNamespaceFixture(t)
	if !s.Object(golden.NamespaceKey).Present {
		t.Fatal("the namespace record is not in the state")
	}
	view, found := a.appDeleteView(Volumes{}, golden.Tenant, golden.App)
	if !found || len(view.Blockers) != 0 {
		t.Fatal("a retired app with a retained namespace is blocked:", view.Blockers)
	}
	if !strings.Contains(strings.Join(view.Removes, "\n"), "namespace "+golden.NamespaceKey) {
		t.Fatal("the dry run does not list the namespace record:", view.Removes)
	}
	// Another app's record with the same shape stays: only this app's own
	// namespace key is admitted.
	decoy := golden.Namespace
	decoy.Key, decoy.Value, decoy.RequestID = "workload/vault/tenant/other/root", `{"decoy":true}`, "decoy"
	var decoyResult state.Result
	var decoyErr error
	if s, decoyResult, decoyErr = state.Apply(s, s.Index()+1, decoy); decoyErr != nil || decoyResult.Code != state.Applied {
		t.Fatal("decoy record", decoyResult, decoyErr)
	}
	others := map[string]state.Object{}
	for key, object := range s.SharedObjects() {
		others[key] = object
	}
	catalog, vault := s.Object(CatalogKey), s.Object(VaultKey)
	next, result := applyDelete(t, s, p, sign(s, "delete", true, view.Revision, AppDelete{Tenant: golden.Tenant, App: golden.App}))
	if result.Code != state.Applied {
		cmd := sign(s, "delete", true, view.Revision, AppDelete{Tenant: golden.Tenant, App: golden.App})
		t.Fatal("delete refused:", result, state.ExplainModule(s, cmd, p.ValidateManaged, p.Reduce, p.AdmitAppPatch))
	}
	if next.Object(golden.NamespaceKey).Present {
		t.Fatal("the namespace record survived the delete")
	}
	if !next.Object(decoy.Key).Present {
		t.Fatal("another app's record went with the delete")
	}
	for key, object := range next.SharedObjects() {
		if key != golden.NamespaceKey && !strings.HasPrefix(key, "control/") && others[key] != object {
			t.Fatal("the delete changed another record:", key)
		}
	}
	for key := range others {
		if _, kept := next.SharedObjects()[key]; !kept && key != golden.NamespaceKey {
			t.Fatal("the delete removed another record:", key)
		}
	}
	if next.Object(VaultKey) != vault {
		t.Fatal("the delete touched the vault book")
	}
	if next.Object(CatalogKey) != catalog {
		t.Fatal("the delete touched another book")
	}
	after, err := p.Apps(next)
	if err != nil {
		t.Fatal("the apps book does not decode after the delete:", err)
	}
	if _, exists := after.entries[appKey(golden.Tenant, golden.App)]; exists || len(after.entries) != 0 {
		t.Fatal("the app is still in the book")
	}
}

// The same delete without the feature in the command is refused and writes
// nothing.
func TestAppDeleteWithoutTheFeatureWritesNothing(t *testing.T) {
	p, s, a, _, golden, sign := retainedNamespaceFixture(t)
	view, _ := a.appDeleteView(Volumes{}, golden.Tenant, golden.App)
	next, result := applyDelete(t, s, p, sign(s, "delete-off", false, view.Revision, AppDelete{Tenant: golden.Tenant, App: golden.App}))
	if result.Code != state.Invalid {
		t.Fatal("delete without the feature was not refused as invalid:", result)
	}
	if !next.Object(golden.NamespaceKey).Present || next.Object(AppsKey) != s.Object(AppsKey) {
		t.Fatal("a refused delete wrote something")
	}
}
