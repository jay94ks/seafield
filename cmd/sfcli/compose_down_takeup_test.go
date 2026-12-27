// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A down sent again takes up the unfinished one of the same deployment; no
// other retirement counts as this request's.
func TestTakenUpDown(t *testing.T) {
	deploy, later := [32]byte{1}, [32]byte{2}
	request := control.AppDown{Operation: "stop-again", Target: &deploy}
	down := control.AppView{DownTarget: &deploy, Retirement: &control.AppRetirementStatus{ID: "stop", Status: "Retiring"}}
	if id, ok := takenUpDown(request, down); !ok || id != "stop" {
		t.Fatal("earlier down not taken up", id, ok)
	}
	redeployed, replacing, delivery, none := down, down, down, down
	redeployed.DownTarget = &later
	replacing.Replacement = &deployment.ReplacementProgress{}
	delivery.CD = &control.AppCDView{Transition: &deployment.DeliveryTransition{}}
	none.Retirement = nil
	for name, view := range map[string]control.AppView{"another deployment": redeployed, "a replacement": replacing, "a delivery": delivery, "no retirement": none} {
		if id, ok := takenUpDown(request, view); ok {
			t.Fatal(name, id)
		}
	}
	if _, ok := takenUpDown(control.AppDown{Operation: "old"}, down); ok {
		t.Fatal("a request without a target took up a down")
	}
}
