// SPDX-License-Identifier: Apache-2.0

package sfcp

import "testing"

// The purpose is a unary member call with one bounded request and answer, and
// a handler is required.
func TestAdoptCheckPurposeShape(t *testing.T) {
	s, ok := purposes[AdoptCheck]
	if !ok || s.name != "adopt-check" || s.shape != ShapeUnary || s.limit != 16 || s.perPeer != 4 {
		t.Fatalf("%+v", s)
	}
	for _, kind := range []uint8{KindRequest, KindResponse} {
		if s.kinds[kind].budget != adoptCheckBudget {
			t.Fatal("kind", kind, "budget")
		}
	}
	if err := (&Transport{}).OnAdoptCheck(nil); err != ErrAdmission {
		t.Fatal("a nil handler was accepted:", err)
	}
}
