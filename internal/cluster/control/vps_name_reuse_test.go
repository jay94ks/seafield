// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/vps"
)

// lab iwtest1 (2026-12-02): a VPS server takes a removed node's name. A
// live server's name is refused; a removed one's is free at once, no
// cleanup first (devel/design/node-internal-id.md).
func TestVPSCreateTakesARemovedName(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), "main")
	cred, err := sealRemembered(f.p.Cluster, "main", "put-main", vps.Credential{AccessKey: "AK-0001", SecretKey: "SECRET"}, key, f.node)
	if err != nil {
		t.Fatal(err)
	}
	accounts, _ := f.p.ProviderAccounts(f.s)
	f.apply("put-main", PutProviderAccountAction, accounts.Revision, ProviderAccountPut{Name: "main", Vendor: "iwinv", Features: []string{ProviderVPSManaged}, Credential: &cred}, state.Applied)
	v, _ := f.p.VPS(f.s)
	f.apply("vps-main", SetVPSAccountAction, v.Revision, VPSAccountSet{Name: "main"}, state.Applied)
	create := VPSServerCreate{Name: "node-b", Account: "main", Zone: "KR1-Z01", Image: "PIMAGE-u", Flavor: "F1", CapKRW: 30000, Port: 7443}
	revision := func() uint64 { v, _ := f.p.VPS(f.s); return v.Revision }

	f.apply("live-name", "create-vps-node", revision(), create, state.NotMet)

	networks := func() tenancy.Networks { r, _ := f.p.Resources(f.s); return r.Networks }
	systemReport(t, f, b, "node-b", "use", true, networks().Revision(), nil, state.Applied)
	retireForTest(t, f, "node-b")
	f.apply("removed-name", "create-vps-node", revision(), create, state.Applied)
	if v, _ := f.p.VPS(f.s); len(v.Servers) != 1 || v.Servers[0].Name != "node-b" || v.Servers[0].Phase != VPSCreating {
		t.Fatalf("servers %+v", v.Servers)
	}
	// The same name again is a live VPS record: refused.
	f.apply("vps-name-again", "create-vps-node", revision(), create, state.NotMet)
}
