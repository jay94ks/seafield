// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"encoding/hex"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/engine"
)

// A node that rotated its identity key twice has three owner labels (the
// original, the middle one and the current one), written as the engine writes
// them, sorted, once each; its containers made under any of them are its own.
func TestANodeThatRotatedItsKeyHasEveryOwnerLabel(t *testing.T) {
	var cluster, k1, k2, k3 [32]byte
	cluster[0], k1[0], k2[0], k3[0] = 9, 1, 2, 3
	e := membership.Entry{Peer: config.Peer{Key: hex.EncodeToString(k3[:])}, Keys: []lifecycle.IdentityTransition{
		{Proof: lifecycle.IdentityProof{Old: k1, New: k2}}, {Proof: lifecycle.IdentityProof{Old: k2, New: k3}},
	}}
	got := nodeOwners(cluster, e)
	want := []string{engine.Owner(cluster, k1), engine.Owner(cluster, k2), engine.Owner(cluster, k3)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := nodeOwners(cluster, membership.Entry{Peer: config.Peer{Key: hex.EncodeToString(k1[:])}}); len(got) != 1 || got[0] != engine.Owner(cluster, k1) {
		t.Fatalf("one key: %v", got)
	}
	if got := nodeOwners(cluster, membership.Entry{}); len(got) != 0 {
		t.Fatalf("no key: %v", got)
	}
}
