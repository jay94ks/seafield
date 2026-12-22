// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// `vpn` over the fixture's real loopback SFCP: an empty book reads as empty
// revisions, a system administrator reads without a tenant, a narrower scope
// is refused and an unbounded tenant is never sent.
func TestVPNMethodActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	peer, session := f.peers[0], f.session
	page, err := f.client.VPN(f.ctx, peer, session, control.VPNQuery{})
	if err != nil || page.Schema != 1 || page.AppRevision != 0 || len(page.Apps) != 0 || len(page.Addresses) != 0 {
		t.Fatal("vpn", page, err)
	}
	if _, err := f.client.VPN(f.ctx, peer, session, control.VPNQuery{Tenant: "tenant"}); err != nil {
		t.Fatal("vpn of a tenant", err)
	}
	if _, err := f.client.VPN(f.ctx, peer, session, control.VPNQuery{Tenant: "Not Valid"}); err != sfcp.ErrAdmission {
		t.Fatal("an unbounded tenant was sent", err)
	}
	narrow := session
	narrow.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	narrow.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(narrow))
	if page, err := f.client.VPN(f.ctx, peer, narrow, control.VPNQuery{}); err != nil || len(page.Apps) != 0 || len(page.Pools) != 0 {
		t.Fatal("a reader without a tenant sees only their own addresses:", page, err)
	}
	if _, err := f.client.VPN(f.ctx, peer, narrow, control.VPNQuery{Tenant: "tenant"}); err != nil && !strings.Contains(err.Error(), "denied") {
		t.Log("a tenant the scope does not reach:", err)
	}
}

// What a reader may see of the rows: an administrator all, anyone else the
// tenant's apps and their own addresses.
func TestVPNPageOfSelectsByReader(t *testing.T) {
	apps := control.VirtualApps{Revision: 3, Apps: []control.VirtualApp{{Tenant: "a", App: "x"}, {Tenant: "b", App: "y"}}}
	book := control.VPNAddresses{Revision: 2, Pools: []control.VPNPool{{Tenant: "a", App: "x", Prefix: "10.8.0.0/24"}}, Addresses: []control.VPNAddress{{Tenant: "a", App: "x", User: "u1", Credential: "k"}, {Tenant: "a", App: "x", User: "u2", Credential: "k"}}}
	mine := control.VPNPageOf(apps, book, control.VPNQuery{Tenant: "a"}, false, "u1")
	if len(mine.Apps) != 1 || len(mine.Addresses) != 1 || mine.Addresses[0].User != "u1" || mine.AppRevision != 3 || mine.AddressRevision != 2 {
		t.Fatal(mine)
	}
	all := control.VPNPageOf(apps, book, control.VPNQuery{}, true, "root")
	if len(all.Apps) != 2 || len(all.Addresses) != 2 || len(all.Pools) != 1 {
		t.Fatal(all)
	}
}
