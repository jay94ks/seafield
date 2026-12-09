// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// compatSession gives the manager a session that may manage its own
// credentials (a login session carries it).
func compatSession(f *nodeStorageFixture) {
	s := f.sessions["manager"]
	s.Scopes = []access.Scope{{Tenant: "*", Actions: append(append([]access.Action(nil), s.Scopes[0].Actions...), access.ManageCredentials)}}
	s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
	f.sessions["manager"] = s
}

func (f *nodeStorageFixture) putBuiltin(record credentials.BuiltinRecord) {
	f.t.Helper()
	report := CredentialStoreReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), RootRevision: f.s.Object(CredentialsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 10, Action: "put", Record: &record}
	report.Signature = ed25519.Sign(f.node, CredentialStoreBytes(report))
	cmd, err := report.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != state.Applied {
		f.t.Fatal("put", r.Code, err)
	}
	f.s = next
}

func compatFact(t *testing.T, f *nodeStorageFixture, op byte) (credentials.CompatFact, credentials.BuiltinRecord) {
	t.Helper()
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	r := credentials.CompatRequest{Schema: 1, Cluster: f.p.Cluster, Owner: owner, Operation: [32]byte{op}, User: u.ID, Username: u.Username, Credential: "docker", ExpectedUserRevision: u.Revision, At: 2, Purposes: []string{"registry"}, Tenants: []string{"tenant"}}
	fact, err := credentials.SignCompatFact(r, f.node)
	if err != nil {
		t.Fatal(err)
	}
	record := credentials.BuiltinRecord{Schema: 1, Cluster: r.Cluster, ID: credentials.BuiltinID(r.Reference()), Reference: r.Reference(), Receipt: r.Receipt(), User: r.User, Credential: r.Credential, Method: access.Password, At: r.At, Sealer: r.Owner}
	record, err = credentials.SealBuiltin(bytes.Repeat([]byte{9}, 32), record, []byte(`{"private":"verifier"}`))
	if err != nil {
		t.Fatal(err)
	}
	return fact, record
}

// compatOn: compat passwords are the 0.1.0 baseline and name no feature.
var compatOn = buildinfo.Features{}

func TestCompatPasswordEntriesNeedTheirFeature(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	fact, record := compatFact(t, f, 1)
	if err := f.p.CompatPasswordAllowed(f.s, f.sessions["manager"], 2, fact.Request); err != nil {
		t.Fatal("allowed", err)
	}
	if err := f.p.CompatPasswordAllowed(f.s, f.sessions["admin"], 2, fact.Request); err == nil {
		t.Fatal("an administrator set another account's compat password")
	}
	own, err := commandFeatures(UserOperation{Change: Change{Action: SetCompatPasswordAction}})
	if err != nil || !own.Empty() {
		t.Fatal("own features", own, err)
	}
	f.putBuiltin(record)
	f.features = compatOn
	f.apply("manager", SetCompatPasswordAction, fact.Request.ExpectedUserRevision, fact, state.Applied)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	v, ok := u.CompatPassword("registry")
	if !ok || v.VerifierRef != fact.Request.Reference() || v.Revision != c.Revision() {
		t.Fatal("installed", v)
	}
	if !c.VerifierReferenced(record.Reference) {
		t.Fatal("the builtin record is not kept")
	}
	// The manager's session survives its own compat password.
	issuer := access.Issuer{Key: f.sessions["manager"].Issuer, Epoch: 1, Enabled: true}
	if err := c.VerifySession(f.sessions["manager"], f.p.Cluster, issuer, 10); err != nil {
		t.Fatal("compat password ended the session", err)
	}
	// Replaying the same fact is a conflict (the account moved).
	f.apply("manager", SetCompatPasswordAction, fact.Request.ExpectedUserRevision, fact, state.ConditionFailed)
	// An administrator revokes it.
	f.apply("admin", DeleteCompatCredentialAction, u.Revision, access.CompatCredentialDelete{User: "manager", Credential: "docker"}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	if u, _ = c.User("manager"); len(u.Credentials) != 1 {
		t.Fatal("delete", u.Credentials)
	}
}

func TestCompatPasswordWithoutSealedRecordIsRefused(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	fact, _ := compatFact(t, f, 2)
	f.features = compatOn
	f.apply("manager", SetCompatPasswordAction, fact.Request.ExpectedUserRevision, fact, state.ConditionFailed)
}

// The builtin store keeps a compat record while a compat password names
// it and prunes it like any password record once none does.
func TestCompatRecordPrunedLikeAPasswordRecord(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	fact, record := compatFact(t, f, 3)
	f.putBuiltin(record)
	f.features = compatOn
	f.apply("manager", SetCompatPasswordAction, fact.Request.ExpectedUserRevision, fact, state.Applied)
	later := func(op byte, at int64) {
		t.Helper()
		f.features = buildinfo.Features{}
		r := fact.Request
		r.Operation, r.Credential, r.At = [32]byte{op}, "spare", at
		next := credentials.BuiltinRecord{Schema: 1, Cluster: r.Cluster, ID: credentials.BuiltinID(r.Reference()), Reference: r.Reference(), Receipt: r.Receipt(), User: r.User, Credential: r.Credential, Method: access.Password, At: r.At, Sealer: r.Owner}
		next, err := credentials.SealBuiltin(bytes.Repeat([]byte{9}, 32), next, []byte(`{"private":"verifier"}`))
		if err != nil {
			t.Fatal(err)
		}
		f.putBuiltin(next)
	}
	later(4, 2+builtinCredentialRetention+1)
	if _, found, _ := f.p.BuiltinCredential(f.s, record.ID); !found {
		t.Fatal("a named compat record was pruned")
	}
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	f.features = compatOn
	f.apply("manager", DeleteCompatCredentialAction, u.Revision, access.CompatCredentialDelete{User: "manager", Credential: "docker"}, state.Applied)
	later(5, 2+builtinCredentialRetention+2)
	if _, found, _ := f.p.BuiltinCredential(f.s, record.ID); found {
		t.Fatal("an unnamed old compat record was kept")
	}
}

func TestCompatRegistryRule(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	fact, record := compatFact(t, f, 6)
	f.putBuiltin(record)
	f.features = compatOn
	f.apply("manager", SetCompatPasswordAction, fact.Request.ExpectedUserRevision, fact, state.Applied)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	v, _ := u.CompatPassword("registry")
	allowed := func(tenant, action string, revision uint64, now int64) bool {
		return f.p.CompatRegistryAllowed(c, "manager", "docker", revision, tenant, "node-a", action, now) == nil
	}
	// The manager manages "tenant": every action there, pull from the cluster
	// registry, nothing that needs the cluster scope.
	for _, action := range []string{"login", "pull", "push", "catalog"} {
		if !allowed("tenant", action, v.Revision, 10) {
			t.Fatal("tenant", action)
		}
	}
	if !allowed("", "pull", v.Revision, 10) || allowed("", "push", v.Revision, 10) || allowed("", "catalog", v.Revision, 10) {
		t.Fatal("cluster registry")
	}
	if allowed("other", "pull", v.Revision, 10) {
		t.Fatal("a tenant outside the scope")
	}
	if allowed("tenant", "pull", v.Revision+1, 10) {
		t.Fatal("another revision")
	}
	if _, _, err := c.CompatCredential("manager", "docker", v.Revision, "s3", 10); err == nil {
		t.Fatal("another purpose")
	}
	// Read only: pull and login, never push or catalog, whatever the roles.
	ro := v
	ro.ReadOnly, ro.Revision = true, 0
	c, err := c.SetCompatPassword("manager", u.Revision, 10, access.CompatPasswordChange{User: "manager", Credential: ro})
	if err != nil {
		t.Fatal(err)
	}
	u, _ = c.User("manager")
	v, _ = u.CompatPassword("registry")
	if !allowed("tenant", "pull", v.Revision, 10) || allowed("tenant", "push", v.Revision, 10) || allowed("tenant", "catalog", v.Revision, 10) {
		t.Fatal("read only")
	}
}
