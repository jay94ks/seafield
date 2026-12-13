// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// NodeShellLive is what the owner of an open node shell session says about
// it while it runs: the last activity and the byte counters. With
// buildinfo.MemberNodeShellActivityMemoryV1 it goes to the leader's memory
// only (R14); Raft keeps the opened and closed facts, and the closed report
// carries the final counters. The leader's value is shown over the committed
// row and never below it.
type NodeShellLive struct {
	Schema            uint8
	Cluster, Reporter [32]byte
	Node, SessionID   string
	At, LastActivity  int64
	BytesIn, BytesOut uint64
	Sequence          uint64
	Signature         []byte
}

func NodeShellLiveBytes(l NodeShellLive) []byte {
	l.Signature = nil
	raw, _ := json.Marshal(l)
	return append([]byte("sfc-node-shell-live-1\x00"), raw...)
}

// CheckNodeShellLive admits a live report on the leader: it is signed by the
// owner of the open session it names and does not go below the committed row.
func (p Policy) CheckNodeShellLive(s state.State, l NodeShellLive) error {
	if l.Schema != 1 || l.Cluster != p.Cluster || l.SessionID == "" || l.Sequence == 0 || l.At <= 0 || l.LastActivity < 0 || l.LastActivity > l.At ||
		len(l.Signature) != ed25519.SignatureSize || !ed25519.Verify(l.Reporter[:], NodeShellLiveBytes(l), l.Signature) {
		return access.ErrInvalid
	}
	b, err := p.NodeShells(s)
	if err != nil {
		return err
	}
	for _, r := range b.Records {
		if r.Session.SessionID != l.SessionID {
			continue
		}
		row := r.Session
		if r.Owner != l.Reporter || row.Node != l.Node || row.State != "opened" || l.LastActivity < row.LastActivity || l.BytesIn < row.BytesIn || l.BytesOut < row.BytesOut {
			return access.ErrDenied
		}
		return nil
	}
	return access.ErrDenied
}

// OverlayNodeShellLive raises the opened rows of page to the live values. A
// live value below the committed row (a stale one after a leader change) or
// for a session that is not open changes nothing, so the page never shows
// less than Raft does.
func OverlayNodeShellLive(page NodeShellSessionsPage, live map[string]NodeShellLive) NodeShellSessionsPage {
	if len(live) == 0 {
		return page
	}
	rows := make([]NodeShellSession, len(page.Sessions))
	copy(rows, page.Sessions)
	for i, row := range rows {
		l, ok := live[row.SessionID]
		if !ok || row.State != "opened" || l.Node != row.Node {
			continue
		}
		rows[i].LastActivity = max(row.LastActivity, l.LastActivity)
		rows[i].BytesIn = max(row.BytesIn, l.BytesIn)
		rows[i].BytesOut = max(row.BytesOut, l.BytesOut)
	}
	page.Sessions = rows
	return page
}
