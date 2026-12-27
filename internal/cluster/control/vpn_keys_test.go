// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// add-vpn-key and delete-vpn-key through the reducer: the account itself or a
// system administrator; a key shared with another account is a failed condition, the
// limit an invalid change; a plain account cannot add to another account.
func TestVPNKeyEntriesThroughTheReducer(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	key := func(seed byte) [32]byte { return [32]byte{seed, 1} }
	mk := func(id string, seed byte) access.Credential {
		return access.Credential{ID: id, Method: access.VPNKey, Enabled: true, PublicKey: key(seed), Label: "laptop"}
	}
	for _, action := range []string{AddVPNKeyAction, DeleteVPNKeyAction} {
		got, err := f.p.CommandFeatures(UserOperation{Change: Change{Action: action}}, f.s, buildinfo.Own)
		if err != nil || !got.Has(buildinfo.MemberVPNKeysV1) {
			t.Fatal(action, "does not name vpn-keys", got, err)
		}
	}
	if buildinfo.Own.Has(buildinfo.MemberVPNKeysV1) {
		t.Fatal("vpn-keys is announced before the VPN seats")
	}
	f.features = buildinfo.Features{}
	f.apply("manager", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk("laptop", 1)}, state.Forbidden)
	f.features, _ = buildinfo.NewFeatures(buildinfo.MemberVPNKeysV1)
	f.apply("manager", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk("laptop", 1)}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	if keys := u.VPNKeys(); len(keys) != 1 || keys[0].PublicKey != key(1) {
		t.Fatalf("keys = %+v", keys)
	}
	// The same public key twice is a failed condition.
	f.apply("manager", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk("again", 1)}, state.ConditionFailed)
	// An administrator adds one to another account's name; a limit is Invalid.
	f.apply("admin", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk("by-admin", 2)}, state.Applied)
	for i := 2; i < access.MaxVPNKeys; i++ {
		c, _ = f.p.Catalog(f.s)
		u, _ = c.User("manager")
		f.apply("manager", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk(fmt.Sprintf("k%d", i), byte(10+i))}, state.Applied)
	}
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	f.apply("manager", AddVPNKeyAction, u.Revision, access.VPNKeyChange{User: "manager", Credential: mk("over", 200)}, state.Invalid)
	f.apply("manager", DeleteVPNKeyAction, u.Revision, access.VPNKeyDelete{User: "manager", Credential: "laptop"}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	if _, _, ok := c.VPNKeyOwner(key(1)); ok {
		t.Fatal("a revoked key is still found")
	}
}
