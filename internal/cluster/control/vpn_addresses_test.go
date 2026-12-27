// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// vpnAddressFixture is a cluster whose admin holds two VPN keys and which has
// the virtual apps "vpn" (10.8.0.0/24) and "small" (10.8.1.0/29) of the tenant.
func vpnAddressFixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f := newBackupCore(t)
	// Neither feature is announced yet: the entries name them as a build
	// that has the seats will.
	f.features = true
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageCredentials, access.CallService, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	for i, id := range []string{"phone", "laptop"} {
		c, err := f.p.Catalog(f.s)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := c.User("admin")
		key := [32]byte{byte(i + 1)}
		f.apply("vk-"+id, AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "admin", Credential: access.Credential{ID: id, Method: access.VPNKey, PublicKey: key, Enabled: true, Label: id}}, state.Applied)
	}
	tunNetwork(t, f, "net", []string{"node-a"})
	for i, app := range []VirtualAppPut{virtualApp("vpn", "10.8.0.0/24"), virtualApp("small", "10.8.1.0/29")} {
		f.apply("vapp-"+app.App, PutVirtualAppAction, uint64(i), app, state.Applied)
	}
	return f
}

func virtualApp(name, pool string) VirtualAppPut {
	return VirtualAppPut{Tenant: "tenant", App: name, Network: "net", Pool: pool, Users: []string{"admin"}, Gateways: []string{"node-a"}}
}

func reserve(app, cred, pool string) VPNAddressReserve {
	return VPNAddressReserve{Tenant: "tenant", App: app, User: "admin", Credential: cred, Pool: pool}
}

func TestVPNAddressIsReservedLowestFirstAndSkipsTheGateway(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("va-1", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Applied)
	f.apply("va-2", ReserveVPNAddressAction, 1, reserve("vpn", "laptop", "10.8.0.0/24"), state.Applied)
	b, err := f.p.VPNAddresses(f.s)
	if err != nil || b.Revision != 2 || len(b.Addresses) != 2 {
		t.Fatal(b, err)
	}
	if a, _ := b.Lookup("tenant", "vpn", "admin", "laptop"); a.Address != "10.8.0.3" {
		t.Fatalf("laptop got %s", a.Address)
	}
	if a, _ := b.Lookup("tenant", "vpn", "admin", "phone"); a.Address != "10.8.0.2" {
		t.Fatalf("phone got %s (10.8.0.1 is the app's own address)", a.Address)
	}
	if p, ok := b.Pool("tenant", "vpn"); !ok || p.Prefix != "10.8.0.0/24" {
		t.Fatalf("pool = %+v", p)
	}
}

func TestVPNAddressRefusals(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vr-1", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Applied)
	// A stale revision loses the compare-and-swap.
	f.apply("vr-2", ReserveVPNAddressAction, 0, reserve("vpn", "laptop", "10.8.0.0/24"), state.ConditionFailed)
	// The same key twice, another pool for the same app, an unknown key; a tenant that does not exist is outside the owner's reach (Forbidden).
	f.apply("vr-3", ReserveVPNAddressAction, 1, reserve("vpn", "phone", "10.8.0.0/24"), state.NotMet)
	f.apply("vr-4", ReserveVPNAddressAction, 1, reserve("vpn", "laptop", "10.9.0.0/24"), state.NotMet)
	f.apply("vr-5", ReserveVPNAddressAction, 1, reserve("vpn", "ghost", "10.8.0.0/24"), state.NotMet)
	f.apply("vr-6", ReserveVPNAddressAction, 1, VPNAddressReserve{Tenant: "nobody", App: "vpn", User: "admin", Credential: "laptop", Pool: "10.8.0.0/24"}, state.Forbidden)
	// A pool that is not a canonical IPv4 prefix of 16 to 29 bits.
	for i, bad := range []string{"", "10.8.0.1/24", "10.8.0.0/30", "10.0.0.0/8", "fd00::/64", "10.8.0.0"} {
		f.apply("vb-"+string(rune('a'+i)), ReserveVPNAddressAction, 1, reserve("vpn", "laptop", bad), state.Invalid)
	}
	// Nothing to release.
	f.apply("vr-7", ReleaseVPNAddressAction, 1, VPNAddressRelease{Tenant: "tenant", App: "vpn", User: "admin", Credential: "laptop"}, state.NotMet)
	b, err := f.p.VPNAddresses(f.s)
	if err != nil || b.Revision != 1 || len(b.Addresses) != 1 || strings.Contains(VPNAddressRefused, " ") {
		t.Fatal(b, err)
	}
}

func TestVPNAddressIsFreedAndReusedAndAnEmptyAppForgetsItsPool(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vf-1", ReserveVPNAddressAction, 0, reserve("small", "phone", "10.8.1.0/29"), state.Applied)
	f.apply("vf-2", ReserveVPNAddressAction, 1, reserve("small", "laptop", "10.8.1.0/29"), state.Applied)
	f.apply("vf-3", ReleaseVPNAddressAction, 2, VPNAddressRelease{Tenant: "tenant", App: "small", User: "admin", Credential: "phone"}, state.Applied)
	f.apply("vf-4", ReserveVPNAddressAction, 3, reserve("small", "phone", "10.8.1.0/29"), state.Applied)
	b, _ := f.p.VPNAddresses(f.s)
	if a, _ := b.Lookup("tenant", "small", "admin", "phone"); a.Address != "10.8.1.2" {
		t.Fatalf("the freed address was not reused: %s", a.Address)
	}
	f.apply("vf-5", ReleaseVPNAddressAction, 4, VPNAddressRelease{Tenant: "tenant", App: "small", User: "admin", Credential: "phone"}, state.Applied)
	f.apply("vf-6", ReleaseVPNAddressAction, 5, VPNAddressRelease{Tenant: "tenant", App: "small", User: "admin", Credential: "laptop"}, state.Applied)
	b, _ = f.p.VPNAddresses(f.s)
	if _, ok := b.Pool("tenant", "small"); ok || len(b.Addresses) != 0 {
		t.Fatalf("an app with no reservation keeps its pool: %+v", b)
	}
	// A /29 holds 8 addresses: network, the app's own, 5 clients, broadcast.
	for i, cred := range []string{"phone", "laptop"} {
		f.apply("vg-"+cred, ReserveVPNAddressAction, 6+uint64(i), reserve("small", cred, "10.8.1.0/29"), state.Applied)
	}
}

func TestVPNAddressNeedsTheKeysAccountOrAClusterManager(t *testing.T) {
	f := vpnAddressFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("vm-1", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Forbidden)
}

func TestVPNAddressesReadAsAnEmptyBookBeforeTheFirstChange(t *testing.T) {
	f := vpnAddressFixture(t)
	b, err := f.p.VPNAddresses(f.s)
	if err != nil || b.Revision != 0 || len(b.Addresses) != 0 || len(b.Pools) != 0 {
		t.Fatal(b, err)
	}
}

func TestAPoolHandsOutOnlyItsClientAddressesAndThenRunsOut(t *testing.T) {
	pool, ok := ValidVPNPool("10.8.0.0/29")
	if !ok {
		t.Fatal("pool")
	}
	b := VPNAddresses{}
	var got []string
	for {
		a, ok := b.next("t", "a", pool)
		if !ok {
			break
		}
		got = append(got, a.String())
		b.Addresses = append(b.Addresses, VPNAddress{Tenant: "t", App: "a", Address: a.String()})
	}
	if strings.Join(got, " ") != "10.8.0.2 10.8.0.3 10.8.0.4 10.8.0.5 10.8.0.6" {
		t.Fatalf("addresses = %v (not the network, the app's own address or the broadcast address)", got)
	}
	// Another app with the same range is not affected.
	if a, ok := b.next("t", "other", pool); !ok || a.String() != "10.8.0.2" {
		t.Fatalf("other app got %v %v", a, ok)
	}
}

func TestAKeyOwnerReservesOnlyInATenantItMayCallServicesOf(t *testing.T) {
	f := vpnAddressFixture(t)
	// The account owns its keys but its reach is another tenant, not this one.
	f.session.Scopes = []access.Scope{{Tenant: "elsewhere", Actions: []access.Action{access.Read, access.CallService}}, {Tenant: "*", Actions: []access.Action{access.ManageCredentials}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("vt-1", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Forbidden)
	if b, err := f.p.VPNAddresses(f.s); err != nil || b.Revision != 0 || len(b.Pools) != 0 {
		t.Fatalf("a refused reservation fixed a pool: %+v %v", b, err)
	}
}

func TestAKeyOwnerMayFreeItsAddressWithoutTheTenantsReach(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vt-2", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Applied)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.ManageCredentials}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("vt-3", ReleaseVPNAddressAction, 1, VPNAddressRelease{Tenant: "tenant", App: "vpn", User: "admin", Credential: "phone"}, state.Applied)
}

// What is deleted takes its addresses with it, so a later key, user or tenant
// of the same name inherits none.
func TestVPNRowsGoWithTheKey(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vg-1", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Applied)
	f.apply("vg-2", ReserveVPNAddressAction, 1, reserve("vpn", "laptop", "10.8.0.0/24"), state.Applied)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := c.User("admin")
	f.apply("vg-3", DeleteVPNKeyAction, u.Revision, access.VPNKeyDelete{User: "admin", Credential: "phone"}, state.Applied)
	b, err := f.p.VPNAddresses(f.s)
	if err != nil || b.Revision != 3 || len(b.Addresses) != 1 || b.Addresses[0].Credential != "laptop" {
		t.Fatal(b, err)
	}
}
