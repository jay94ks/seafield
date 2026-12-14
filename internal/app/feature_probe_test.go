// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"
)

func TestFeatureProbeChecksOncePerTTLAndAllocatesNothing(t *testing.T) {
	var p featureProbe
	calls, state := 0, false
	check := func() bool { calls++; return state }
	now := time.Unix(1000, 0)
	for i := 0; i < 1000; i++ {
		if p.get(now.Add(time.Duration(i)*time.Millisecond), 5*time.Second, check) {
			t.Fatal("reported on while the check said off")
		}
	}
	if calls != 1 {
		t.Fatalf("%d real checks inside one ttl", calls)
	}
	state = true
	if p.get(now.Add(time.Second), 5*time.Second, check) {
		t.Fatal("changed before the ttl")
	}
	if !p.get(now.Add(6*time.Second), 5*time.Second, check) || calls != 2 {
		t.Fatalf("did not follow the check after the ttl (calls=%d)", calls)
	}
	if n := testing.AllocsPerRun(1000, func() { p.get(now.Add(6*time.Second), 5*time.Second, check) }); n != 0 {
		t.Fatalf("a probe hit allocates %v", n)
	}
}
