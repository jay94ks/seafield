// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/deployment"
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

func TestPermitRefusalIsSaidOnlyWhenItsReasonChanges(t *testing.T) {
	var d permitDenials
	k := permitDenialKey{index: 1, method: "app-native-permit", source: deployment.ObjectRef{Key: "ingress/a/b/http"}}
	if !d.reasonChanged(k, "x") || d.reasonChanged(k, "x") {
		t.Fatal("the same reason must be said once")
	}
	k.index = 2
	if d.reasonChanged(k, "x") {
		t.Fatal("a new state index alone must not say it again")
	}
	if !d.reasonChanged(k, "y") {
		t.Fatal("a changed reason must be said")
	}
	d.reasonCleared(k)
	if !d.reasonChanged(k, "y") {
		t.Fatal("a refusal after a granted permit must be said again")
	}
}
