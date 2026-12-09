// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// A source that the same server now holds under its other key (jay2 after
// a key rotation, 2026-12-01) is superseded for the earlier key's owner,
// and the other way round; a foreign key and the owner itself are not.
func TestOwnsPhysicallyNamesOnlyTheOtherKeysOfThisServer(t *testing.T) {
	current := &Runtime{Identity: &identity.Identity{Public: [32]byte{1}}}
	earlier := &Runtime{parentRuntime: current, historicalOwner: true, Identity: &identity.Identity{Public: [32]byte{2}}}
	current.nativeOwners = []*Runtime{earlier}
	if !earlier.ownsPhysically([32]byte{1}) || !current.ownsPhysically([32]byte{2}) {
		t.Fatal("the other key of this server was not found")
	}
	if earlier.ownsPhysically([32]byte{2}) || current.ownsPhysically([32]byte{1}) || earlier.ownsPhysically([32]byte{3}) {
		t.Fatal("itself or a foreign key counted as this server's")
	}
}

// Only a record with no Bridge and nothing in flight is left as it is.
func TestSupersededBridgeDone(t *testing.T) {
	var done reconcile.Record
	if !supersededBridgeDone(done) {
		t.Fatal("an empty record must be finished")
	}
	applied := done
	applied.State.Applied = reconcile.Resource{Generation: 1, Present: true, Spec: "{}"}
	pending := done
	pending.State.Pending = &reconcile.Operation{}
	wanted := done
	wanted.State.Desired.Resource = reconcile.Resource{Generation: 1, Present: true, Spec: "{}"}
	for _, r := range []reconcile.Record{applied, pending, wanted} {
		if supersededBridgeDone(r) {
			t.Fatal("a record with a Bridge or an operation counted as finished", r.State)
		}
	}
}
