// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestVirtualAppIsDeclaredReplacedAndDeleted(t *testing.T) {
	f := vpnAddressFixture(t)
	b, err := f.p.VirtualApps(f.s)
	if err != nil || b.Revision != 2 || len(b.Apps) != 2 || b.Apps[0].App != "small" || b.Apps[1].App != "vpn" {
		t.Fatal(b, err)
	}
	// Replacing the declaration moves the revision; a stale revision is refused.
	changed := virtualApp("vpn", "10.8.0.0/24")
	changed.Egress = []string{"93.184.216.34"}
	f.apply("va-1", PutVirtualAppAction, 2, changed, state.Applied)
	f.apply("va-2", PutVirtualAppAction, 2, changed, state.ConditionFailed)
	a, ok := mustVirtual(t, f).Lookup("tenant", "vpn")
	if !ok || len(a.Egress) != 1 || a.Egress[0] != "93.184.216.34" || a.Revision != 3 {
		t.Fatalf("%+v", a)
	}
	f.apply("va-3", DeleteVirtualAppAction, 3, VirtualAppSelection{Tenant: "tenant", App: "small"}, state.Applied)
	f.apply("va-4", DeleteVirtualAppAction, 4, VirtualAppSelection{Tenant: "tenant", App: "small"}, state.NotMet)
	if b := mustVirtual(t, f); len(b.Apps) != 1 || b.Revision != 4 || strings.Contains(VirtualAppRefused, " ") {
		t.Fatal(b)
	}
}

func mustVirtual(t *testing.T, f *backupCoreFixture) VirtualApps {
	t.Helper()
	b, err := f.p.VirtualApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVirtualAppRefusals(t *testing.T) {
	f := vpnAddressFixture(t)
	put := func(id string, rev uint64, mod func(*VirtualAppPut), want state.Code) {
		t.Helper()
		v := virtualApp("other", "10.8.2.0/24")
		mod(&v)
		f.apply(id, PutVirtualAppAction, rev, v, want)
	}
	put("vr-net", 2, func(v *VirtualAppPut) { v.Network = "nonet" }, state.NotMet)
	put("vr-user", 2, func(v *VirtualAppPut) { v.Users = []string{"ghost"} }, state.NotMet)
	put("vr-node", 2, func(v *VirtualAppPut) { v.Gateways = []string{"ghost"} }, state.NotMet)
	put("vr-tenant", 2, func(v *VirtualAppPut) { v.Tenant = "nobody" }, state.Forbidden)
	put("vr-nogw", 2, func(v *VirtualAppPut) { v.Gateways = nil }, state.Invalid)
	put("vr-dup", 2, func(v *VirtualAppPut) { v.Users = []string{"admin", "admin"} }, state.Invalid)
	put("vr-pool", 2, func(v *VirtualAppPut) { v.Pool = "10.8.2.1/24" }, state.Invalid)
	put("vr-egress", 2, func(v *VirtualAppPut) { v.Egress = []string{"not-a-prefix"} }, state.Invalid)
	f.apply("vr-del", DeleteVirtualAppAction, 2, VirtualAppSelection{Tenant: "tenant", App: "ghost"}, state.NotMet)
	if b := mustVirtual(t, f); b.Revision != 2 {
		t.Fatal(b)
	}
}

// A virtual app cannot move its pool nor be deleted while a key holds an
// address in it, and it never shares a name with a real app.
func TestVirtualAppWaitsForItsReservations(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vh-1", ReserveVPNAddressAction, 0, reserve("small", "phone", "10.8.1.0/29"), state.Applied)
	f.apply("vh-2", PutVirtualAppAction, 2, virtualApp("small", "10.8.3.0/29"), state.NotMet)
	f.apply("vh-3", DeleteVirtualAppAction, 2, VirtualAppSelection{Tenant: "tenant", App: "small"}, state.NotMet)
	// The users and the egress may change while it holds addresses.
	same := virtualApp("small", "10.8.1.0/29")
	same.Egress = []string{"1.1.1.1"}
	f.apply("vh-4", PutVirtualAppAction, 2, same, state.Applied)
	f.apply("vh-5", ReleaseVPNAddressAction, 1, VPNAddressRelease{Tenant: "tenant", App: "small", User: "admin", Credential: "phone"}, state.Applied)
	f.apply("vh-6", DeleteVirtualAppAction, 3, VirtualAppSelection{Tenant: "tenant", App: "small"}, state.Applied)
}

// Reserving needs the virtual app, its own pool and a user it lists.
func TestVPNAddressNeedsTheVirtualAppItsPoolAndItsUser(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("vn-1", ReserveVPNAddressAction, 0, reserve("missing", "phone", "10.8.0.0/24"), state.NotMet)
	f.apply("vn-2", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/25"), state.NotMet)
	f.apply("vn-3", ReserveVPNAddressAction, 0, reserve("vpn", "phone", "10.8.0.0/24"), state.Applied)
}

// An app and a virtual app share one name space of the tenant.
func TestVirtualAppRefusesTheNameOfARealApp(t *testing.T) {
	f, _ := downCASFixture(t)
	f.features = true
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	managedDNSTaskCoreSubmit(t, f, "first", deployment.ResourceKey("task", "tenant", "first", "web"), true, state.Applied)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("vc-1", PutVirtualAppAction, 0, virtualApp("first", "10.8.0.0/24"), state.NotMet)
}
