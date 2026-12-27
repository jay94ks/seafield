// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/webd"
)

// The writer through real voters: the hold and its number outlive the leader,
// another server is refused, and a leader that lost its majority renews
// nothing.
func TestWebWriterThroughLeaderChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedVoters(t, ctx, t.TempDir(), admin, 3)
	for _, n := range m.Nodes {
		m.wait("web-daemon on every server", func() bool {
			return n.Engine().ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) && n.liveHoldsActive()
		})
	}
	ask := func(i int, do string, a webd.WriterAnswer) webd.WriterAnswer {
		return m.Nodes[i].webWriter(ctx, do, a.Term, a.Seq)
	}
	leader := -1
	m.wait("leader", func() bool {
		for i, n := range m.Nodes {
			if n.Engine().IsLeader() {
				leader = i
			}
		}
		return leader >= 0
	})
	// The writer is not the leader: the leader is the one that goes.
	stays, other := (leader+1)%3, (leader+2)%3
	var held webd.WriterAnswer
	m.wait("take", func() bool {
		held = ask(stays, webd.WriterTake, webd.WriterAnswer{})
		return held.Reason == "" && held.Seq != 0
	})
	if got := ask(other, webd.WriterTake, webd.WriterAnswer{}); got.Reason != "held" || got.Node != m.Peers[stays].ID {
		t.Fatal("another server", got)
	}
	old := m.Nodes[leader]
	if err := old.Close(); err != nil {
		t.Log(err)
	}
	m.Nodes[leader] = nil
	m.wait("renew under the new leader", func() bool {
		got := ask(stays, webd.WriterRenew, held)
		if got.Reason == "not-holder" {
			t.Fatal("the hold was lost", got)
		}
		return got.Reason == "" && got.Term == held.Term && got.Seq == held.Seq
	})
	if got := ask(other, webd.WriterTake, webd.WriterAnswer{}); got.Reason != "held" {
		t.Fatal("another server after the change", got)
	}
	// Cut the holder's leader off from its majority.
	for i, n := range m.Nodes {
		if i != stays && n != nil {
			if err := n.Close(); err != nil {
				t.Log(err)
			}
			m.Nodes[i] = nil
		}
	}
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	if got := m.Nodes[stays].webWriter(short, webd.WriterRenew, held.Term, held.Seq); got.Reason == "" {
		t.Fatal("renewed without a majority", got)
	}
}
