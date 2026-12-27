// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"testing"
)

// An Inventory handed out earlier never changes: Apps.Inventory returns the
// committed one itself, not a copy, because every change clones the record
// before it writes. This walks a whole retirement (send, settle, proof,
// delete of every target) and then a redeploy, keeping every Inventory it
// passes through, and checks at the end that each still encodes to the bytes
// it was decoded from.
func TestInventoriesNeverChangeInPlace(t *testing.T) {
	x := newInventoryFixture(t)
	x.all()
	var seen []Inventory
	remember := func() { seen = append(seen, x.a) }
	remember()
	x.keep(x.a.Retire(x.a.Revision(), x.f.c, "alice", "everything", "submitter", 1, nil, true))
	remember()
	for _, step := range x.b.ReleaseOrder() {
		if step.Kind == "volume" {
			continue // retained data is closed by a receipt, not by removal
		}
		x.remove(step.Key)
		remember()
	}
	if next, err := x.a.FinishRetirement(x.a.Revision()); err == nil {
		x.keep(next, nil)
		remember()
	}
	for i, a := range seen {
		if a.raw == nil {
			t.Fatalf("inventory %d was not decoded", i)
		}
		fresh, err := json.Marshal(a.d)
		if err != nil || !bytes.Equal(fresh, a.raw) {
			t.Fatalf("inventory %d (revision %d) changed after it was handed out", i, a.Revision())
		}
		if kept, err := a.Encode(); err != nil || !bytes.Equal(kept, a.raw) {
			t.Fatalf("inventory %d encodes differently from its bytes", i)
		}
	}
	if len(seen) < 3 {
		t.Fatalf("only %d inventories walked", len(seen))
	}
}
