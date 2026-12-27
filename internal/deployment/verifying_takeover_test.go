// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The same file again does not replace a waiting deploy.
func TestSupersedeRefusesTheSameInput(t *testing.T) {
	var p blueprintRecord
	p.Input.Name = "shop"
	old := Execution{d: executionRecord{Operation: "waits", Plan: p}}
	var refused *InputError
	if err := (Inventory{}).supersede(old, Blueprint{p}); !errors.As(err, &refused) || refused.Code != "TAKEOVER_SAME_INPUT" {
		t.Fatal(err)
	}
	p.Input.Name = "other"
	if err := (Inventory{}).supersede(old, Blueprint{p}); err != nil {
		t.Fatal(err)
	}
}

// Only a change of health paths is answered with how to make it.
func TestHealthPathOnly(t *testing.T) {
	old := IngressDeclaration{Routes: []IngressRouteDeclaration{{Service: "web", Port: 8080}}}
	claim := func() Claim {
		raw, _ := json.Marshal(old)
		value, _ := json.Marshal(GoalCommand{Config: raw})
		var c Claim
		c.Command.Value = string(value)
		return c
	}()
	step := func(health string, port uint16) Step {
		next := IngressDeclaration{Routes: []IngressRouteDeclaration{{Service: "web", Port: port, HealthPath: health}}}
		raw, _ := json.Marshal(next)
		return Step{Goal: raw}
	}
	if !healthPathOnly(claim, step("/readyz", 8080)) || healthPathOnly(claim, step("/readyz", 8081)) || healthPathOnly(claim, step("", 8080)) {
		t.Fatal("health path only")
	}
}

// A command with no result yet keeps a deploy from being replaced; a step
// never sent does not.
func TestUnverifiedNeedsEveryResult(t *testing.T) {
	sent := StageRecord{Command: &state.Command{}, Result: &state.Result{Code: state.Applied}}
	waiting := Execution{d: executionRecord{Stages: []StageRecord{sent, {}}}}
	if waiting.Status() != "Applying" || !waiting.unverified() {
		t.Fatal("waits for a dependency", waiting.Status())
	}
	open := Execution{d: executionRecord{Stages: []StageRecord{sent, {Command: &state.Command{}}}}}
	if open.unverified() {
		t.Fatal("a command without a result")
	}
	if (Execution{d: executionRecord{Stages: []StageRecord{{}}}}).unverified() {
		t.Fatal("nothing sent")
	}
}
