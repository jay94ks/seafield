// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"testing"
)

func bigSnapshot(n int) snapshot {
	d := snapshot{Schema: 1, Index: uint64(n) + 1, Principals: []principalRow{{Actor: "user/admin", Principal: principal{Epoch: 1, Rights: Admin}}}}
	d.Objects = make([]objectRow, n)
	for i := range d.Objects {
		d.Objects[i] = objectRow{Key: fmt.Sprintf("control/object/%08d", i), Revision: uint64(i) + 1, Generation: 1, Value: []byte(`{"k":"v"}`), Present: true}
	}
	return d
}

// Opening a state from its rows must cost O(n log n), not O(n²): doubling the
// object count must not quadruple the work.
func BenchmarkFromRows(b *testing.B) {
	for _, n := range []int{25_000, 50_000, 100_000} {
		d := bigSnapshot(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := fromRows(d); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Reading every object must not copy the whole map per caller.
func BenchmarkObjectsAll(b *testing.B) {
	s, err := fromRows(bigSnapshot(100_000))
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Objects-copy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = s.Objects("")
		}
	})
	b.Run("SharedObjects", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = s.SharedObjects()
		}
	})
}

func TestSharedObjectsMatchesObjectsAndCopiesStayPrivate(t *testing.T) {
	s, err := fromRows(bigSnapshot(500))
	if err != nil {
		t.Fatal(err)
	}
	shared, copied := s.SharedObjects(), s.Objects("")
	if len(shared) != 500 || len(copied) != 500 {
		t.Fatal(len(shared), len(copied))
	}
	for k, o := range shared {
		if copied[k] != o {
			t.Fatal("different object", k)
		}
	}
	// A copy handed out by Objects is the caller's own.
	for k := range copied {
		delete(copied, k)
		break
	}
	if len(s.SharedObjects()) != 500 {
		t.Fatal("writing to a copy changed the shared map")
	}
	// A later state does not change what this snapshot shares.
	next := s
	next.putObject("control/object/new", Object{Revision: 9, Generation: 1, Value: "x", Present: true})
	if len(next.SharedObjects()) != 501 || len(s.SharedObjects()) != 500 {
		t.Fatal("a candidate changed another snapshot's objects")
	}
}
