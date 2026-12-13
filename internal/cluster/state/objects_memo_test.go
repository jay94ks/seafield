// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func walkAll(s State) map[string]Object {
	v := map[string]Object{}
	s.objects.walk("", func(k string, o Object) bool { v[k] = o; return true })
	return v
}

// A candidate's map is the parent's memoized map patched with the keys the
// apply wrote; it must equal a walk of the tree, for adds, changes and deletes,
// across a sequence of applies.
func TestObjectsMemoPatchedMapEqualsWalk(t *testing.T) {
	s := benchState(300)
	if got := s.Objects(""); len(got) != 300 {
		t.Fatalf("%d objects", len(got))
	}
	for i := 0; i < 40; i++ {
		key := fmt.Sprintf("workload/bench/%08d", i*7%300)
		var c Command
		switch i % 3 {
		case 0: // change
			o := s.Object(key)
			c = Command{Actor: "admin", Epoch: 1, RequestID: fmt.Sprint("r", i), Key: key, Value: fmt.Sprint("v", i), Expected: o.Revision}
		case 1: // add
			c = Command{Actor: "admin", Epoch: 1, RequestID: fmt.Sprint("r", i), Key: fmt.Sprintf("workload/new/%d", i), Value: "n"}
		default: // delete (a tombstone stays in the map)
			o := s.Object(key)
			c = Command{Actor: "admin", Epoch: 1, RequestID: fmt.Sprint("r", i), Key: key, Delete: true, Expected: o.Revision}
		}
		next, _, err := Apply(s, s.Index()+1, c)
		if err != nil {
			t.Fatal(i, err)
		}
		if next.objectsParent == nil || next.touched == nil {
			t.Fatal("a candidate lost its parent or write set")
		}
		got := next.Objects("")
		if want := walkAll(next); !reflect.DeepEqual(got, want) {
			t.Fatalf("entry %d: patched map differs from a walk", i)
		}
		if i%3 == 2 { // a delete leaves a tombstone row; Objects includes it, as a walk does
			if o, ok := got[key]; !ok || o.Present {
				t.Fatalf("entry %d: deleted %s should stay in the map as a tombstone, got %+v %v", i, key, o, ok)
			}
		}
		s = next
	}
}

// Without the parent's map (evicted, restored, no write set) it walks.
func TestObjectsMemoFallsBackToWalk(t *testing.T) {
	s := benchState(50)
	next, _, err := Apply(s, 2, Command{Actor: "admin", Epoch: 1, RequestID: "a", Key: "workload/bench/00000001", Value: "y", Expected: 1})
	if err != nil {
		t.Fatal(err)
	}
	next.touched = nil // as after a snapshot restore
	if got := next.Objects(""); !reflect.DeepEqual(got, walkAll(next)) {
		t.Fatal("walk fallback differs")
	}
	other := benchState(50)
	next2, _, _ := Apply(other, 2, Command{Actor: "admin", Epoch: 1, RequestID: "b", Key: "workload/bench/00000002", Value: "z", Expected: 1})
	next2.objectsParent = s.objects.root // a parent that was never memoized for this tree
	if got := next2.Objects(""); !reflect.DeepEqual(got, walkAll(next2)) {
		t.Fatal("unmemoized parent: result differs")
	}
}

// BenchmarkObjectsPerEntry is what one committed entry costs the validation
// stages that ask for the whole object map: the patched map against the walk
// (the old behaviour, forced by dropping the parent).
func BenchmarkObjectsPerEntry(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		base := benchState(n)
		base.Objects("") // the committed parent's map is memoized
		for _, mode := range []string{"patched", "walk"} {
			b.Run(fmt.Sprintf("%d/%s", n, mode), func(b *testing.B) {
				b.ReportAllocs()
				cur := base
				for i := 0; i < b.N; i++ {
					key := fmt.Sprintf("workload/bench/%08d", i%n)
					c := Command{Actor: "admin", Epoch: 1, RequestID: fmt.Sprint("bench-", i), Key: key, Value: "y", Expected: cur.Object(key).Revision}
					next, _, err := Apply(cur, cur.Index()+1, c)
					if err != nil {
						b.Fatal(err)
					}
					if mode == "walk" {
						next.objectsParent = nil
					}
					_ = next.Objects("")
					cur = next // the next entry derives from this one, whose map is now memoized
				}
			})
		}
	}
}

// The memoized maps stay under the byte budget: a map above it is not kept,
// and kept ones are dropped oldest first, without changing what a reader gets.
func TestObjectsMemoStaysUnderTheByteBudget(t *testing.T) {
	old := objectsMemoBudget.Load()
	defer SetObjectsMemoBudget(old)
	small, big := benchState(100), benchState(1000)
	SetObjectsMemoBudget(objectsMapCost(1000) - 1)
	objectsMemo.entries = [4]objectsMemoEntry{}
	if got := big.SharedObjects(); len(got) != 1000 {
		t.Fatalf("%d objects", len(got))
	}
	if objectsMemo.total() != 0 {
		t.Fatal("a map above the budget was kept")
	}
	if got := small.SharedObjects(); len(got) != 100 || objectsMemo.total() != objectsMapCost(100) {
		t.Fatalf("a map under the budget was not kept: %d, %d", len(got), objectsMemo.total())
	}
	SetObjectsMemoBudget(objectsMapCost(150))
	other := benchState(100)
	_ = other.SharedObjects()
	if objectsMemo.total() > objectsMapCost(150) {
		t.Fatalf("kept %d bytes over a budget of %d", objectsMemo.total(), objectsMapCost(150))
	}
	if !reflect.DeepEqual(other.SharedObjects(), walkAll(other)) {
		t.Fatal("budget changed what a reader gets")
	}
}

func TestSharedObjectsGuardNamesAWritingCaller(t *testing.T) {
	s := benchState(10)
	check := GuardSharedObjectsForTest()
	_ = s.SharedObjects()
	if err := check(); err != nil {
		t.Fatal("a reader was blamed:", err)
	}
	check = GuardSharedObjectsForTest()
	m := s.SharedObjects()
	m["workload/injected"] = Object{Revision: 1}
	if err := check(); err == nil || !strings.Contains(err.Error(), "objects_memo_test.go") {
		t.Fatalf("a write was not named: %v", err)
	}
}
