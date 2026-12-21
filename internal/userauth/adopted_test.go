// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Pages are sorted by old ID, hold at most AdoptedPageSize rows, and chain
// through Next until every row has been read exactly once.
func TestAdoptedPagesCoverEveryRowOnce(t *testing.T) {
	items := map[string]control.AdoptedItem{}
	total := api.AdoptedPageSize*2 + 5
	for i := 0; i < total; i++ {
		items[fmt.Sprintf("t%04d", i)] = control.AdoptedItem{Digest: fmt.Sprintf("d%d", i), NewID: fmt.Sprintf("n%d", i)}
	}
	seen := map[string]bool{}
	q := api.AdoptedQuery{Kind: "tenants"}
	for pages := 0; ; pages++ {
		page := adoptedPage(q, items)
		if len(page.Rows) > api.AdoptedPageSize || pages > 3 {
			t.Fatal("page too large or too many pages", len(page.Rows), pages)
		}
		for _, r := range page.Rows {
			if seen[r.OldID] || r.OldID <= q.After || items[r.OldID].NewID != r.NewID {
				t.Fatalf("row %q repeated, out of order or wrong", r.OldID)
			}
			seen[r.OldID] = true
			q.After = r.OldID
		}
		if page.Next == "" {
			break
		}
		if page.Next != q.After {
			t.Fatal("Next is not the last row")
		}
	}
	if len(seen) != total {
		t.Fatal("rows read", len(seen), "of", total)
	}
}

// The adopted read over the real loopback SFCP and Raft: a cluster
// administrator reads an empty list for every kind, an unknown kind and a
// narrower session are refused.
func TestAdoptedReadActualWire(t *testing.T) {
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
	for _, kind := range []string{"tenants", "secrets"} {
		got, err := f.client.Adopted(f.ctx, peer, session, kind)
		if err != nil || len(got) != 0 {
			t.Fatal("adopted", kind, got, err)
		}
	}
	if _, err := f.client.Adopted(f.ctx, peer, session, "no-such-kind"); err == nil {
		t.Fatal("unknown kind accepted")
	}
	narrow := session
	narrow.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	narrow.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(narrow))
	if _, err := f.client.Adopted(f.ctx, peer, narrow, "tenants"); err == nil {
		t.Fatal("adopted read beyond scope")
	}
}
