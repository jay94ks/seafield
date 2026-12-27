// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/live"
)

// The old and the new key of a server both name it; another key names none.
func TestMemberByRotatedKey(t *testing.T) {
	before, after := [32]byte{1}, [32]byte{2}
	entry := membership.Entry{Peer: config.Peer{ID: "node", Key: hex.EncodeToString(before[:])}}
	entry.Keys = []lifecycle.IdentityTransition{{Proof: lifecycle.IdentityProof{Old: before, New: after}}}
	d := membership.Directory{Entries: []membership.Entry{entry}}
	for _, k := range [][32]byte{before, after} {
		if node, ok := memberByKey(d, k); !ok || node != "node" {
			t.Fatal(k[0], node, ok)
		}
	}
	if _, ok := memberByKey(d, [32]byte{3}); ok {
		t.Fatal("a key no server had")
	}
}

// The writer of a server that is no member is freed 30 s after the leader
// first saw that; being seen as a member, or not being able to look, starts
// over, and so does a new leader.
func TestWebGone(t *testing.T) {
	var g webGone
	h := live.Hold{Resource: webWriterResource, Holder: [32]byte{1}, Term: 1, Seq: 1}
	at := func(s int) time.Time { return time.Unix(int64(s), 0) }
	for i, step := range []struct {
		at            int
		term          uint64
		member, known bool
		lost          bool
	}{
		{at: 0, term: 1, known: true},
		{at: 29, term: 1, known: true},
		{at: 30, term: 1, known: true, lost: true},
		{at: 31, term: 1, member: true, known: true},
		{at: 100, term: 1, known: true},
		{at: 120, term: 1},
		{at: 140, term: 1, known: true},
		{at: 160, term: 2, known: true},
		{at: 190, term: 2, known: true, lost: true},
	} {
		if got := g.lost(at(step.at), step.term, h, step.member, step.known); got != step.lost {
			t.Fatal(i, got)
		}
	}
}
