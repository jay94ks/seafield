// SPDX-License-Identifier: Apache-2.0

package api

import "testing"

func TestRefusalText(t *testing.T) {
	r := Refusal{Code: RefuseSignedInFuture, Reason: "issued ahead", Skew: 4200, Target: &RefusalTarget{Book: "control/image-builds", Tenant: "vt", Want: 12, Have: 13}, Wait: &RefusalWait{On: "lock", ID: "image-build/vt/a"}}
	want := "SIGNED_IN_FUTURE: issued ahead; on control/image-builds vt (sent revision 12, now 13); waiting on lock image-build/vt/a; signed 4.2s ahead of this server's clock"
	if !r.Valid() || r.Text() != want {
		t.Fatalf("%v %q", r.Valid(), r.Text())
	}
	for _, bad := range []Refusal{{}, {Code: "lower"}, {Code: "X", Reason: "two\nlines"}} {
		if bad.Valid() {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
