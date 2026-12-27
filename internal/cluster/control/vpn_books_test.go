// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The virtual app and VPN address actions name member virtual-apps, which no
// build announces yet.
func TestVPNBooksAreNotAnnounced(t *testing.T) {
	f := newNodeStorageFixture(t)
	for _, action := range []string{PutVirtualAppAction, DeleteVirtualAppAction, ReserveVPNAddressAction, ReleaseVPNAddressAction} {
		got, err := f.p.CommandFeatures(UserOperation{Change: Change{Action: action}}, f.s, buildinfo.Own)
		if err != nil || !got.Has(buildinfo.MemberVirtualAppsV1) {
			t.Fatal(action, "does not name virtual-apps", got, err)
		}
	}
	if buildinfo.Own.Has(buildinfo.MemberVirtualAppsV1) {
		t.Fatal("virtual-apps is announced before the VPN seats")
	}
	// A cluster that never used the books writes neither on a cleanup.
	writes, code := f.p.dropVPNRows(f.s, UserOperation{}, "tenant", "manager", func(VPNAddress) bool { return true })
	if code != state.Applied || len(writes) != 0 {
		t.Fatal("cleanup of empty books wrote", writes, code)
	}
}
