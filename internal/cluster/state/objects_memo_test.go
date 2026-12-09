// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"testing"
)

func memoFixture(n int) State {
	var s State
	for i := range n {
		s.objects.set(fmt.Sprintf("workload/task/t/app/svc-%05d", i), Object{Revision: uint64(i + 1), Generation: 1, Value: `{"Kind":"task"}`, Present: true})
	}
	return s
}

// Each caller owns its copy of the whole map: a change to one copy is not
// seen by the next caller, and a later tree sees its own objects.
func TestWholeObjectMapIsSharedOnlyAsCopies(t *testing.T) {
	s := memoFixture(10)
	a := s.Objects("")
	delete(a, "workload/task/t/app/svc-00000")
	a["extra"] = Object{Present: true}
	b := s.Objects("")
	if len(b) != 10 || b["extra"].Present {
		t.Fatal("a caller's copy changed the next caller's map", len(b))
	}
	next := s
	next.objects.set("workload/task/t/app/svc-99999", Object{Revision: 99, Present: true})
	if len(next.Objects("")) != 11 || len(s.Objects("")) != 10 {
		t.Fatal("trees confused")
	}
	for key, o := range s.Objects("") {
		if got, _ := s.objects.get(key); got != o {
			t.Fatal(key)
		}
	}
}

func BenchmarkWholeObjectMap(b *testing.B) {
	s := memoFixture(5000)
	b.Run("walk", func(b *testing.B) {
		for range b.N {
			v := map[string]Object{}
			s.objects.walk("", func(k string, o Object) bool { v[k] = o; return true })
		}
	})
	b.Run("objects", func(b *testing.B) {
		for range b.N {
			_ = s.Objects("")
		}
	})
}
