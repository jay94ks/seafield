// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A virtual app and its addresses are adopted once, at the same addresses,
// replaced by a later export and taken back; the old node ids become ours.
func TestAdoptVirtualAppAndAddresses(t *testing.T) {
	f := vpnAddressFixture(t)
	f.apply("node", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	app := virtualApp("home", "10.8.2.0/24")
	app.Gateways = []string{oldNodeA}
	first := settingItem(t, "virtual-apps", "tenant/home", app, "")
	f.apply("app", AdoptVirtualAppAction, 0, first, state.Applied)
	f.apply("app-again", AdoptVirtualAppAction, 0, first, state.NotMet)
	b, err := f.p.VirtualApps(f.s)
	got, ok := b.Lookup("tenant", "home")
	if err != nil || !ok || got.Gateways[0] != "node-a" {
		t.Fatalf("apps: %+v %v", b, err)
	}
	// An app declared here is not overwritten.
	f.apply("taken", AdoptVirtualAppAction, 0, settingItem(t, "virtual-apps", "tenant/vpn", virtualAppAt("vpn", "10.8.0.0/24", oldNodeA), ""), state.NotMet)

	// .9 with nothing below it: not the lowest free one, and it stays.
	row := VPNAddressAdoption{Tenant: "tenant", App: "home", User: "admin", Credential: "phone", Pool: "10.8.2.0/24", Address: "10.8.2.9"}
	for i, bad := range []string{"10.8.2.0", "10.8.2.1", "10.8.2.255", "10.8.3.9"} {
		x := row
		x.Address = bad
		f.apply("bad-"+string(rune('a'+i)), AdoptVPNAddressAction, 0, settingItem(t, "vpn-addresses", "tenant/home/admin/phone", x, ""), state.NotMet)
	}
	stranger := row
	stranger.Credential = "ghost"
	f.apply("ghost", AdoptVPNAddressAction, 0, settingItem(t, "vpn-addresses", "tenant/home/admin/ghost", stranger, ""), state.NotMet)
	address := settingItem(t, "vpn-addresses", "tenant/home/admin/phone", row, "")
	f.apply("address", AdoptVPNAddressAction, 0, address, state.Applied)
	f.apply("address-again", AdoptVPNAddressAction, 0, address, state.NotMet)
	same := row
	same.Credential = "laptop"
	f.apply("same-address", AdoptVPNAddressAction, 0, settingItem(t, "vpn-addresses", "tenant/home/admin/laptop", same, ""), state.NotMet)
	listed, err := f.p.Adopted(f.s, "vpn-addresses")
	if err != nil || listed["tenant/home/admin/phone"].Digest != address.Digest {
		t.Fatalf("adopted: %+v %v", listed, err)
	}

	// The app cannot be taken back while the key holds its address.
	f.apply("app-held", AdoptVirtualAppAction, 0, settingItem(t, "virtual-apps", "tenant/home", nil, first.Digest), state.NotMet)
	row.Address = "10.8.2.10"
	moved := settingItem(t, "vpn-addresses", "tenant/home/admin/phone", row, address.Digest)
	f.apply("moved", AdoptVPNAddressAction, 0, moved, state.Applied)
	f.apply("released", AdoptVPNAddressAction, 0, settingItem(t, "vpn-addresses", "tenant/home/admin/phone", nil, moved.Digest), state.Applied)
	addresses, err := f.p.VPNAddresses(f.s)
	if err != nil || len(addresses.Addresses) != 0 || len(addresses.Pools) != 0 || len(addresses.Adopted) != 0 {
		t.Fatalf("addresses: %+v %v", addresses, err)
	}
	f.apply("app-gone", AdoptVirtualAppAction, 0, settingItem(t, "virtual-apps", "tenant/home", nil, first.Digest), state.Applied)
	b, err = f.p.VirtualApps(f.s)
	if _, ok := b.Lookup("tenant", "home"); err != nil || ok || len(b.Adopted) != 0 {
		t.Fatalf("apps: %+v %v", b, err)
	}
}

func virtualAppAt(name, pool, node string) VirtualAppPut {
	v := virtualApp(name, pool)
	v.Gateways = []string{node}
	return v
}
