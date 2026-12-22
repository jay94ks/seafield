// SPDX-License-Identifier: Apache-2.0

package network

import "testing"

func TestTheVirtualOwnerIsPerClusterAndAppAndNeverEmpty(t *testing.T) {
	c1, c2 := [32]byte{1}, [32]byte{2}
	a1, a2 := [32]byte{7}, [32]byte{8}
	v := VirtualOwner(c1, a1)
	if v == ([32]byte{}) || v != VirtualOwner(c1, a1) {
		t.Fatal("not stable or empty")
	}
	if v == VirtualOwner(c1, a2) || v == VirtualOwner(c2, a1) {
		t.Fatal("another app or cluster gets the same owner")
	}
}
