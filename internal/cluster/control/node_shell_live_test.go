// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func signedLive(f *backupCoreFixture, l NodeShellLive) NodeShellLive {
	l.Schema, l.Cluster = 1, f.p.Cluster
	l.Reporter = [32]byte(f.node.Public().(ed25519.PublicKey))
	l.Signature = ed25519.Sign(f.node, NodeShellLiveBytes(l))
	return l
}

// The leader admits a live report only from the owner of an open session and
// never below the committed row; the page shows the live value over the
// committed one and never less than it.
func TestNodeShellLiveAdmissionAndOverlay(t *testing.T) {
	f := nodeShellCore(t)
	nodeShellEnable(t, f, "node-a", false)
	nodeShellApply(t, f, f.session, f.admin, "live-shell", "open-node-shell", 0, NodeShellOpen{Node: "node-a", Cols: 80, Rows: 24}, 2, state.Applied)
	good := NodeShellLive{Node: "node-a", SessionID: "live-shell", At: 10, LastActivity: 9, BytesIn: 5, BytesOut: 7, Sequence: 1}
	if f.p.CheckNodeShellLive(f.s, signedLive(f, good)) == nil {
		t.Fatal("a live report for a queued session was admitted")
	}
	nodeShellOwnerReport(t, f, f.node, NodeShellReport{Node: "node-a", Kind: "opened", SessionID: "live-shell", At: 3, LastActivity: 3}, state.Applied)
	if err := f.p.CheckNodeShellLive(f.s, signedLive(f, good)); err != nil {
		t.Fatal("owner live report refused", err)
	}
	forged := signedLive(f, good)
	forged.BytesIn++
	if f.p.CheckNodeShellLive(f.s, forged) == nil {
		t.Fatal("a live report with a bad signature was admitted")
	}
	foreign := good
	foreign.SessionID = "other"
	if f.p.CheckNodeShellLive(f.s, signedLive(f, foreign)) == nil {
		t.Fatal("a live report for an unknown session was admitted")
	}
	below := good
	below.LastActivity = 1
	if f.p.CheckNodeShellLive(f.s, signedLive(f, below)) == nil {
		t.Fatal("a live report below the committed row was admitted")
	}

	b, _ := f.p.NodeShells(f.s)
	page := NodeShellSessionsPage{Schema: 1, Sessions: []NodeShellSession{}}
	r, _ := b.Record("live-shell")
	page.Sessions = append(page.Sessions, r.Session)
	over := OverlayNodeShellLive(page, map[string]NodeShellLive{"live-shell": good})
	if got := over.Sessions[0]; got.BytesIn != 5 || got.BytesOut != 7 || got.LastActivity != 9 {
		t.Fatal("live values not shown", got)
	}
	if page.Sessions[0].BytesIn != 0 {
		t.Fatal("the overlay changed the committed page")
	}
	// A stale value below the committed row never lowers it.
	page.Sessions[0].BytesIn, page.Sessions[0].LastActivity = 50, 30
	over = OverlayNodeShellLive(page, map[string]NodeShellLive{"live-shell": good})
	if got := over.Sessions[0]; got.BytesIn != 50 || got.LastActivity != 30 || got.BytesOut != 7 {
		t.Fatal("a stale live value lowered the page", got)
	}
	// A closed row keeps its final counters.
	page.Sessions[0].State = "closed"
	page.Sessions[0].BytesIn = 1
	over = OverlayNodeShellLive(page, map[string]NodeShellLive{"live-shell": good})
	if over.Sessions[0].BytesIn != 1 {
		t.Fatal("the overlay changed a closed row")
	}
}
