// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"
	"time"
)

func TestPermitDenialIsReusedOnlyOnTheSameState(t *testing.T) {
	var d permitDenials
	now := time.Now()
	k := permitDenialKey{index: 10, epoch: 1, method: "app-native-permit"}
	if d.denied(k, now) != nil {
		t.Fatal("nothing denied yet")
	}
	want := errors.New("denied")
	d.deny(k, want, now)
	if got := d.denied(k, now.Add(time.Second)); !errors.Is(got, want) {
		t.Fatalf("same state: %v", got)
	}
	next := k
	next.index = 11
	if d.denied(next, now) != nil {
		t.Fatal("a later state must be asked again")
	}
	if d.denied(k, now.Add(permitDenialFor+time.Second)) != nil {
		t.Fatal("a denial is not kept past its bound")
	}
}
