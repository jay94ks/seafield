// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"testing"
	"time"
)

func TestLimiterOneLinePerIntervalWithCount(t *testing.T) {
	l := &limiter{keys: map[string]*limitState{}}
	t0 := time.Unix(1000, 0)
	if ok, d := l.allow("a", t0, 10*time.Second); !ok || d != 0 {
		t.Fatalf("first: %v %d", ok, d)
	}
	for i := 0; i < 5; i++ {
		if ok, _ := l.allow("a", t0.Add(time.Duration(i+1)*time.Second), 10*time.Second); ok {
			t.Fatal("allowed inside the interval")
		}
	}
	if ok, _ := l.allow("b", t0.Add(time.Second), 10*time.Second); !ok {
		t.Fatal("another key is limited too")
	}
	if ok, d := l.allow("a", t0.Add(10*time.Second), 10*time.Second); !ok || d != 5 {
		t.Fatalf("after interval: %v %d, want true 5", ok, d)
	}
}
