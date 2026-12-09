// SPDX-License-Identifier: Apache-2.0

package state

import (
	"slices"
	"sync"
	"testing"
)

// A prefix mark moves when an object under the prefix changes and stays
// when only objects elsewhere change.
func TestObjectsMarkFollowsItsPrefix(t *testing.T) {
	s := initial()
	apply := func(c Command) {
		t.Helper()
		if result := mustApply(t, &s, c); result.Code != Applied {
			t.Fatal("mark fixture mutation", result)
		}
	}
	apply(command("mark-a", "group/a", "one", 0))
	apply(command("mark-other", "other/x", "one", 0))
	prefix := "workload/group/"
	before := s.ObjectsMark(prefix)
	if before != s.ObjectsMark(prefix) {
		t.Fatal("mark is not stable on one State")
	}
	apply(command("mark-other-2", "other/y", "two", 0))
	if s.ObjectsMark(prefix) != before {
		t.Fatal("a change outside the prefix moved its mark")
	}
	apply(command("mark-a-2", "group/a", "two", s.Object("workload/group/a").Revision))
	if s.ObjectsMark(prefix) == before {
		t.Fatal("a change under the prefix kept its mark")
	}
	moved := s.ObjectsMark(prefix)
	apply(command("mark-b", "group/b", "new", 0))
	if s.ObjectsMark(prefix) == moved {
		t.Fatal("a new key under the prefix kept its mark")
	}
}

// A State restored from a snapshot never shares a mark with the one it was
// taken from: a memo keyed by the mark decodes again after a restore.
func TestObjectsMarkNewAfterRestore(t *testing.T) {
	s := initial()
	if result := mustApply(t, &s, command("restore-a", "group/a", "one", 0)); result.Code != Applied {
		t.Fatal(result)
	}
	raw, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"workload/group/", "workload/group/a", "control/members", ""} {
		if restored.ObjectsMark(prefix) == s.ObjectsMark(prefix) {
			t.Fatalf("%q: restored State shares the mark", prefix)
		}
	}
}

// The test-only tracer sees the key or prefix of every read, and nothing
// after it stops.
func TestTraceObjectReadsForTest(t *testing.T) {
	s := initial()
	var mu sync.Mutex
	var got []string
	stop := TraceObjectReadsForTest(func(key string, prefix bool) {
		mu.Lock()
		defer mu.Unlock()
		if prefix {
			key += "*"
		}
		got = append(got, key)
	})
	_ = s.Object("a/b")
	_ = s.Objects("c/")
	for range s.RangeObjects("d/") {
	}
	stop()
	_ = s.Object("after")
	if !slices.Equal(got, []string{"a/b", "c/*", "d/*"}) {
		t.Fatal(got)
	}
}
