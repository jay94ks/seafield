// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"reflect"
	"testing"
)

// ReadClaims and ClaimCount answer exactly what the copying Claims answers,
// and a slice taken before a transition does not change under the reader.
func TestReadClaimsMatchesClaims(t *testing.T) {
	x := runningReplacementFixture(t)
	check := func(step string) {
		t.Helper()
		owned, read := x.a.Claims(), x.a.ReadClaims()
		if len(owned) == 0 {
			t.Fatal(step, "fixture has no claims")
		}
		if !reflect.DeepEqual(owned, read) || x.a.ClaimCount() != len(owned) {
			t.Fatal(step, "ReadClaims differs from Claims")
		}
		owned[0].Removed = !owned[0].Removed // an owned copy is the caller's own
		if reflect.DeepEqual(owned, x.a.ReadClaims()) {
			t.Fatal(step, "a change to a Claims copy reached the inventory")
		}
	}
	check("start")
	before := x.a.ReadClaims()
	snapshot := x.a.Claims()
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	if !reflect.DeepEqual(before, snapshot) {
		t.Fatal("a transition changed a slice taken earlier")
	}
	check("after a transition")
}

// The idle passes read every app's claims every few seconds: the copy cost
// per call before (Claims) and after (ReadClaims).
func TestReadClaimsCost(t *testing.T) {
	x := runningReplacementFixture(t)
	var bytes [2]int64
	for k, name := range []string{"Claims", "ReadClaims"} {
		r := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if k == 0 {
					_ = x.a.Claims()
				} else {
					_ = x.a.ReadClaims()
				}
			}
		})
		bytes[k] = r.AllocedBytesPerOp()
		t.Logf("%s: %d ns/op %d B/op %d allocs/op", name, r.NsPerOp(), r.AllocedBytesPerOp(), r.AllocsPerOp())
	}
	if bytes[1] != 0 || bytes[0] == 0 {
		t.Fatalf("copy cost before %d B, after %d B", bytes[0], bytes[1])
	}
}
