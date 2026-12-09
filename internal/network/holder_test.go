// SPDX-License-Identifier: Apache-2.0

package network

import (
	"path/filepath"
	"testing"
)

// After rotate-key a Bridge stays in the journal of the key that made it;
// Holder finds that retained manager, and the current one once it has the key.
func TestHolderFindsTheManagerWhoseJournalHasTheBridge(t *testing.T) {
	_, s, _, _ := hookFixture(t)
	old, err := openManager(filepath.Join(t.TempDir(), "journal.db"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := openManager(filepath.Join(t.TempDir(), "journal.db"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Desired("bridge/system", 1, 3, &s, 1); err != nil {
		t.Fatal(err)
	}
	cur.retained = map[string]*Manager{"old": old}
	if cur.Holder("bridge/system") != old {
		t.Fatal("retained holder not found")
	}
	if cur.Holder("bridge/missing") != nil {
		t.Fatal("holder for a key nobody has")
	}
	if err := cur.Desired("bridge/system", 1, 3, &s, 1); err != nil {
		t.Fatal(err)
	}
	if cur.Holder("bridge/system") != cur {
		t.Fatal("current manager not preferred")
	}
	var none *Manager
	if none.Holder("bridge/system") != nil {
		t.Fatal("nil manager")
	}
}
