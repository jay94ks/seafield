// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// A refused plan decodes to the zero blueprint every time and is never kept in
// the memo.
func TestBlueprintMemoNeverKeepsARefusedPlan(t *testing.T) {
	bad := []byte(`{"Schema":1}`)
	before := blueprintMemo.len()
	for range 2 {
		if b := decodeBlueprintOnce(bad); len(b.Steps()) != 0 {
			t.Fatal("a refused plan decoded")
		}
	}
	if after := blueprintMemo.len(); after != before {
		t.Fatalf("a refused plan was kept: %d -> %d", before, after)
	}
}

// The memo holds at most its limit and drops the least recently used first.
func TestBlueprintLRUIsBoundedAndDropsTheOldest(t *testing.T) {
	c := newBlueprintLRU(3)
	key := func(i byte) [32]byte { return [32]byte{i} }
	for i := byte(1); i <= 3; i++ {
		c.put(key(i), Blueprint{})
	}
	if _, ok := c.get(key(1)); !ok { // 1 is now the most recent; 2 the oldest
		t.Fatal("entry 1 missing")
	}
	c.put(key(4), Blueprint{})
	if c.len() != 3 {
		t.Fatalf("len %d, want 3", c.len())
	}
	if _, ok := c.get(key(2)); ok {
		t.Fatal("the least recently used entry was kept")
	}
	for _, i := range []byte{1, 3, 4} {
		if _, ok := c.get(key(i)); !ok {
			t.Fatalf("entry %d was dropped", i)
		}
	}
	for i := byte(10); i < 200; i++ {
		c.put(key(i), Blueprint{})
	}
	if c.len() != 3 {
		t.Fatalf("len %d after many puts, want 3", c.len())
	}
}
