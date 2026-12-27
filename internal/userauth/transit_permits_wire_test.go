// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// `transit-permits` over the fixture's real loopback SFCP: an empty book is
// revision 0 with no rows, a system administrator reads it, a narrower scope
// is refused.
func TestTransitPermitsMethodActualWire(t *testing.T) {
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
	page, err := f.client.TransitPermits(f.ctx, peer, session)
	if err != nil || page.Schema != 1 || page.Revision != 0 || len(page.Permits) != 0 {
		t.Fatal("transit-permits", page, err)
	}
	narrow := session
	narrow.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	narrow.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(narrow))
	if _, err := f.client.TransitPermits(f.ctx, peer, narrow); err == nil {
		t.Fatal("a reader without ManageCluster read the relays")
	}
}

// The page marks the nodes that are no longer members, and leaves the entry.
func TestTransitPermitPageMarksGoneNodes(t *testing.T) {
	book := control.TransitPermits{Revision: 4, Permits: []control.TransitPermit{{Relay: "r", Members: []string{"a", "b", "c"}}}}
	page := control.TransitPermitPageOf(book, func(n string) bool { return n == "b" })
	row := page.Permits[0]
	if page.Revision != 4 || row.RelayGone || len(row.Members) != 3 || len(row.Gone) != 1 || row.Gone[0] != "b" {
		t.Fatal(page)
	}
	if control.TransitPermitPageOf(book, func(n string) bool { return n == "r" }).Permits[0].RelayGone != true {
		t.Fatal("a gone relay is not marked")
	}
}
