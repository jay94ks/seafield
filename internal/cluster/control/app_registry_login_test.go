// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/secrets"
)

// vaultCheckpoint writes v as the fixture's Vault object.
func (f *backupCoreFixture) vaultCheckpoint(v Vault) {
	f.t.Helper()
	writes, code := f.p.vaultCheckpoint(f.s, v)
	if code != state.Applied {
		f.t.Fatal("vault checkpoint", code)
	}
	cmd := state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("fixture-vault-%d", f.s.Index()), Key: VaultKey, Expected: f.s.Object(VaultKey).Revision, Value: "fixed-fixture"}
	next, r, err := state.ApplyReduced(f.s, f.s.Index()+1, cmd, f.p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || r.Code != state.Applied {
		f.t.Fatal("fixture vault", r, err)
	}
	f.s = next
}

// protectedRegistryLogin gives tenant a protected Vault with one Secret,
// "registry-login", holding the given keys, and makes the node an approval
// issuer, the way a product registry login looks after its owner approved
// the group. The login is then used by an app through commitAppApprovals.
func (f *backupCoreFixture) protectedRegistryLogin(keys ...string) {
	f.protectedSecret("registry-login", keys...)
}

// protectedSecret is protectedRegistryLogin for any Secret id (the first call
// makes the tenant's protected tree and the approval issuer; later calls add
// a Secret to the same tree).
func (f *backupCoreFixture) protectedSecret(id string, keys ...string) {
	f.t.Helper()
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageSecrets, access.ManageRegistry, access.ManageTrust)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	c, err := f.p.Catalog(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.p.Vault(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	tree, existed := v.Trees["tenant"]
	if !existed {
		if tree, err = secrets.NewTree(f.p.Cluster, "tenant", "root"); err != nil {
			f.t.Fatal(err)
		}
	}
	tree, err = tree.Create(c, "admin", tree.Revision(), secrets.Object{ID: id, Parent: "root", Kind: secrets.Secret, Reference: secrets.Reference{Profile: "vault", Object: "tenant/" + id, Revision: 1, Keys: keys}})
	if err != nil {
		f.t.Fatal(err)
	}
	if existed {
		v.Trees["tenant"] = tree
		f.vaultCheckpoint(v)
		return
	}
	root, _ := tree.Object("root")
	if tree, err = tree.BeginPasswordChange(c, "admin", "root", "fixture-password", root.Revision); err != nil {
		f.t.Fatal(err)
	}
	root, _ = tree.Object("root")
	if tree, err = tree.ActivatePassword(c, "admin", "root", "fixture-password", "fixture-verifier", true, root.Revision); err != nil {
		f.t.Fatal(err)
	}
	root, _ = tree.Object("root")
	if tree, err = tree.SetApprovalAge(c, "admin", "root", root.Revision, 3600); err != nil {
		f.t.Fatal(err)
	}
	v.Trees["tenant"] = tree
	if v.Approvals, err = v.Approvals.SetIssuer(c, "admin", v.Approvals.Revision(), [32]byte(f.node.Public().(ed25519.PublicKey)), true); err != nil {
		f.t.Fatal(err)
	}
	f.vaultCheckpoint(v)
}

// commitAppApprovals commits the Vault approvals the app's accepted origin
// needs for its Secret uses (what the owner's approval step does).
func (f *backupCoreFixture) commitAppApprovals(app string, at int64) {
	f.t.Helper()
	apps, _ := f.p.Apps(f.s)
	entry := apps.entry(appKey("tenant", app))
	current, err := f.p.Current(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	uses, err := current.approvalUsesFor(f.s, f.session, at, &entry.Origin, nil)
	if err != nil {
		f.t.Fatal("approval uses", err)
	}
	c, _ := f.p.Catalog(f.s)
	for realm, rows := range uses {
		v, err := f.p.Vault(f.s)
		if err != nil {
			f.t.Fatal(err)
		}
		plan, err := v.Trees[realm].Plan(c, rows)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, target := range plan.Required {
			v, _ = f.p.Vault(f.s)
			issuer, _ := v.Approvals.Issuer([32]byte(f.node.Public().(ed25519.PublicKey)))
			target.IssuerPolicy = issuer.Policy
			target.ApprovalID = "fixture-" + target.Group
			approval := secrets.Approval{Schema: 1, Issuer: issuer.Key, Payload: secrets.ApprovalPayload{ApprovedAt: at, Fact: "secret-group-use-approved", Target: target}}
			approval.Signature = ed25519.Sign(f.node, secrets.ApprovalBytes(approval))
			f.apply("commit-"+target.ApprovalID, "vault-commit-approval", v.Approvals.Revision(), VaultApproval{Realm: realm, Approval: approval, Capacity: 8}, state.Applied)
		}
	}
}

// registrySource puts the tenant's external registry source: a password
// login read from registry-login under the given username key.
func (f *backupCoreFixture) registrySource(id string, expected uint64, usernameKey string) {
	f.t.Helper()
	src := images.Source{Tenant: "tenant", ID: "docker", Authority: "docker.io", Repository: "**", Enabled: true, Auth: "password", Credential: &images.SourceCredential{Realm: "tenant", ID: "registry-login", UsernameKey: usernameKey, PasswordKey: "password"}}
	f.apply(id, "put-external-registry", expected, ExternalRegistryPut{src}, state.Applied)
}

// applyWithFeatures is apply for an entry that names the given cluster
// features, the way sfcd writes them into begin-app (CommandFeatures).
func (f *backupCoreFixture) applyWithFeatures(id, action string, expected uint64, payload any, want state.Code, features ...buildinfo.Feature) {
	f.t.Helper()
	raw, e := ChangeBytes(action, "admin", expected, payload)
	if e != nil {
		f.t.Fatal(e)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, e := op.SignedCommand()
	if e != nil {
		f.t.Fatal(e)
	}
	used, ok := buildinfo.NewFeatures(features...)
	if !ok {
		f.t.Fatal("features")
	}
	cmd.Features = used
	next, r, e := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if e != nil || r.Code != want {
		f.t.Fatal(id, r.Code, want, e, r.Reason)
	}
	f.s = next
}
