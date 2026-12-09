// SPDX-License-Identifier: Apache-2.0

package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/storage"
)

// A node keeps serving its tree through an election or its own restart;
// only a node cut off for ingressTreeLost counts as lost (Jay 2026-12-03).
func TestIngressTreeContactSurvivesRestartAndElections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reports.db")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.UnixMilli(1_800_000_000_000)
	var run ingressTreeRun
	if !run.lost(store, time.Time{}, base) {
		t.Fatal("a new node with no contact on record served")
	}
	if run.lost(store, base, base) {
		t.Fatal("contact now is lost")
	}
	// An election: no leader for five minutes.
	if run.lost(store, time.Time{}, base.Add(5*time.Minute)) {
		t.Fatal("an election closed the tree")
	}
	if !run.lost(store, time.Time{}, base.Add(ingressTreeLost+time.Second)) {
		t.Fatal("a node cut off past ingressTreeLost still serves")
	}
	// Contact again, then a restart two minutes later with no leader yet.
	run.lost(store, base.Add(20*time.Minute), base.Add(20*time.Minute))
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var restarted ingressTreeRun
	if restarted.lost(store, time.Time{}, base.Add(22*time.Minute)) {
		t.Fatal("a restart closed the tree")
	}
	var late ingressTreeRun
	if !late.lost(store, time.Time{}, base.Add(20*time.Minute+ingressTreeLost+time.Second)) {
		t.Fatal("a node away past ingressTreeLost served after restart")
	}
}
