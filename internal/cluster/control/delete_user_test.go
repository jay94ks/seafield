// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// deleteFixtureRecord puts a sealed builtin record of user into the store.
func deleteFixtureRecord(f *nodeStorageFixture, user, credential string, op byte) credentials.BuiltinRecord {
	f.t.Helper()
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	r := credentials.InitialRequest{Schema: 1, Cluster: f.p.Cluster, Owner: owner, Operation: [32]byte{op}, User: user, Username: user, Credential: credential, Profile: credentials.BuiltinProfile, Method: access.Password, At: 2}
	record := credentials.BuiltinRecord{Schema: 1, Cluster: r.Cluster, ID: credentials.BuiltinID(r.Reference()), Reference: r.Reference(), Receipt: r.Receipt(), User: r.User, Credential: r.Credential, Method: r.Method, At: r.At, Sealer: r.Owner}
	record, err := credentials.SealBuiltin(bytes.Repeat([]byte{9}, 32), record, []byte(`{"private":"verifier"}`))
	if err != nil {
		f.t.Fatal(err)
	}
	report := CredentialStoreReport{Schema: 1, Cluster: f.p.Cluster, Reporter: owner, RootRevision: f.s.Object(CredentialsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 10, Action: "put", Record: &record}
	report.Signature = ed25519.Sign(f.node, CredentialStoreBytes(report))
	cmd, err := report.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != state.Applied {
		f.t.Fatal("put", res.Code, err)
	}
	f.s = next
	return record
}

func TestDeleteUser(t *testing.T) {
	f := newNodeStorageFixture(t)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	own, err := commandFeatures(UserOperation{Change: Change{Action: DeleteUserAction}})
	if err != nil || !own.Empty() {
		t.Fatal("delete-user names a baseline feature", own, err)
	}
	// Still turned on.
	f.apply("admin", DeleteUserAction, u.Revision, access.UserDelete{User: "manager"}, state.UserEnabled)
	off := access.User{ID: u.ID, Username: u.Username, Enabled: false, SystemAdmin: u.SystemAdmin}
	f.apply("admin", "put-user", u.Revision, off, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	gone := deleteFixtureRecord(f, "manager", "recovery-old", 1)
	kept := deleteFixtureRecord(f, "admin", "password", 2)
	before := f.s
	command := f.apply("admin", DeleteUserAction, u.Revision, access.UserDelete{User: "manager"}, state.Applied)
	events, err := f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()})
	if err != nil || len(events) != 1 || events[0].Kind != "user-deleted" || events[0].Scope != "cluster" || !strings.Contains(events[0].Detail.Reason, "manager") {
		t.Fatal("user-deleted event", events, err)
	}
	c, _ = f.p.Catalog(f.s)
	if _, ok := c.User("manager"); ok || !c.UserIDRetired("manager") {
		t.Fatal("not deleted")
	}
	// Its builtin records (verifiers, recovery seals) go in the same entry.
	if _, found, _ := f.p.BuiltinCredential(f.s, gone.ID); found {
		t.Fatal("a deleted account's builtin record was kept")
	}
	if _, found, _ := f.p.BuiltinCredential(f.s, kept.ID); !found {
		t.Fatal("another account's builtin record was removed")
	}
	// Its sessions end at the next check.
	issuer := access.Issuer{Key: f.sessions["manager"].Issuer, Epoch: 1, Enabled: true}
	if c.VerifySession(f.sessions["manager"], f.p.Cluster, issuer, 10) == nil {
		t.Fatal("a deleted account's session still verifies")
	}
	// The plan counts the kept tombstones.
	plan, err := f.p.ReadUserDeletePlan(f.s, f.sessions["admin"], 10, buildinfo.Own, UserDeletePlanQuery{User: "admin"})
	if err != nil || plan.Code != CodeDeleteSelf || plan.Tombstones != 1 || plan.MaxTombstones != access.MaxDeletedUsers {
		t.Fatal("plan tombstones", plan, err)
	}
	// The ID never comes back.
	f.apply("admin", "put-user", 0, access.User{ID: "manager", Username: "manager", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte{7}, Enabled: true}}}, state.UserIDRetired)
}
