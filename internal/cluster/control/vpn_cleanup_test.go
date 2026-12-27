// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func addKeyAndReserve(t *testing.T, f *backupCoreFixture, user string, seed byte, book uint64) {
	t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := c.User(user)
	f.apply("key-"+user, AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: user, Credential: access.Credential{ID: "k", Method: access.VPNKey, PublicKey: [32]byte{seed, 7}, Enabled: true, Label: "k"}}, state.Applied)
	f.apply("addr-"+user, ReserveVPNAddressAction, book, VPNAddressReserve{Tenant: "tenant", App: "vpn", User: user, Credential: "k", Pool: "10.8.0.0/24"}, state.Applied)
}

// delete-user takes the account's addresses and its place in every user list.
func TestVPNRowsGoWithADeletedUser(t *testing.T) {
	f := vpnAddressFixture(t)
	gone := access.User{ID: "gone", Username: "gone", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte{9, 9}, Enabled: true}}}
	f.apply("make", "put-user", 0, gone, state.Applied)
	both := virtualApp("vpn", "10.8.0.0/24")
	both.Users = []string{"admin", "gone"}
	f.apply("list", PutVirtualAppAction, 2, both, state.Applied)
	addKeyAndReserve(t, f, "admin", 3, 0)
	addKeyAndReserve(t, f, "gone", 4, 1)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("gone")
	f.apply("off", "put-user", u.Revision, access.User{ID: "gone", Username: "gone"}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("gone")
	f.apply("delete", DeleteUserAction, u.Revision, access.UserDelete{User: "gone"}, state.Applied)
	addresses, err := f.p.VPNAddresses(f.s)
	if err != nil || len(addresses.Addresses) != 1 || addresses.Addresses[0].User != "admin" {
		t.Fatal(addresses, err)
	}
	app, ok := mustVirtual(t, f).Lookup("tenant", "vpn")
	if !ok || !slices.Equal(app.Users, []string{"admin"}) {
		t.Fatal(app)
	}
}

// finish-tenant-retirement takes the tenant's virtual apps and addresses and
// leaves another tenant's; without a session it is refused while they are
// there.
func TestVPNRowsGoWithARetiredTenant(t *testing.T) {
	f := vpnAddressFixture(t)
	addKeyAndReserve(t, f, "admin", 3, 0)
	f.apply("other-tenant", "create-tenant", 0, TenantID{ID: "other"}, state.Applied)
	catalog, _ := f.p.Catalog(f.s)
	other, _ := catalog.Tenant("other")
	f.apply("other-node", "set-nodes", other.Revision, NodeChangeTo("other", other.AllowedNodes, []string{"node-a"}), state.Applied)
	network := tenancy.TUNDefinition{Tenant: "other", Name: "theirnet", Members: []tenancy.TUNNode{{Node: "node-a", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81.0.0/24"), Gateway: netip.MustParseAddr("10.81.0.1"), MTU: 1280}}}}}
	res, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	managedDNSChange(t, f, "other-net", "create-tun-network", res.Networks.Revision(), network, state.Applied)
	theirs := virtualApp("theirs", "10.9.0.0/24")
	theirs.Tenant, theirs.Network = "other", "theirnet"
	f.apply("theirs", PutVirtualAppAction, 2, theirs, state.Applied)

	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageVolumes, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	selection := TenantRetirementSelection{Tenant: "tenant", Operation: "tenant-delete"}
	f.apply("retire-begin", "begin-tenant-retirement", tenantFixtureState(t, f).Revision, selection, state.Applied)
	f.apply("explicit-delete", "delete-volume", f.core().Revision(), f.scope, state.Applied)
	// The tenant's network goes too; the virtual app that named it stays
	// until the tenant does.
	res, err = f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := res.Networks.NamedNetwork("tenant", "net", "node-a")
	managedDNSChange(t, f, "net-drain", "drain-network", mine.Revision, NetworkSelection{Tenant: "tenant", ID: mine.ID}, state.Applied)
	res, err = f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	drained, _ := res.Networks.Network("tenant", mine.ID)
	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Tenant: "tenant", Network: mine.ID, Node: "node-a", Owner: mine.Owner, Generation: mine.Generation, Revision: drained.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(f.node, tenancy.NetworkClosureBytes(closure))
	managedDNSChange(t, f, "net-leave", "leave-tun-network", drained.Revision, closure, state.Applied)
	report := tenantFixtureReport(t, f)
	work, err := f.p.VolumeDeletePermit(f.s, report.Proof.Owner, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	proof := volumes.NativeRemoved{Schema: 1, Scope: f.scope, Owner: work.Native.Owner, Key: volumes.NativeKey(work.Native.Spec), Generation: work.Native.Generation, DeleteRevision: work.Revision}
	proof.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(proof))
	raw, _ := json.Marshal(VolumeDeleteReport{Operation: "delete", Schema: 1, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(VolumesKey).Revision, At: 2, Proof: proof})
	command, err := f.p.ResolveVolumeDeleteReport(f.s, report.Proof.Owner, raw)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(command state.Command, want state.Code) {
		t.Helper()
		next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != want {
			t.Fatal(command.RequestID, result, err)
		}
		f.s = next
	}
	apply(command, state.Applied)
	report = tenantFixtureReport(t, f)
	raw, _ = json.Marshal(report)
	if command, err = f.p.ResolveTenantRetirementReport(f.s, report.Proof.Owner, raw); err != nil {
		t.Fatal(err)
	}
	apply(command, state.Applied)

	// The account's client key, without a session: refused, nothing left
	// behind.
	change, err := ChangeBytes("finish-tenant-retirement", "admin", tenantFixtureState(t, f).Revision, selection)
	if err != nil {
		t.Fatal(err)
	}
	admin := [32]byte(f.admin.Public().(ed25519.PublicKey))
	keyed := state.Command{Kind: state.Module, Actor: hex.EncodeToString(admin[:]), Epoch: f.s.ModuleEpoch(), RequestID: "keyed-finish", Key: CatalogKey, Expected: f.s.Object(CatalogKey).Revision, Value: string(change)}
	if writes, code := f.p.Reduce(f.s, keyed); code != state.NotMet || len(writes) != 1 {
		t.Fatal("finished with its rows still there", code, len(writes))
	}

	f.apply("retire-finish", "finish-tenant-retirement", tenantFixtureState(t, f).Revision, selection, state.Applied)
	apps := mustVirtual(t, f)
	if len(apps.Apps) != 1 || apps.Apps[0].Tenant != "other" {
		t.Fatal(apps)
	}
	addresses, err := f.p.VPNAddresses(f.s)
	if err != nil || len(addresses.Addresses) != 0 || len(addresses.Pools) != 0 {
		t.Fatal(addresses, err)
	}
}
