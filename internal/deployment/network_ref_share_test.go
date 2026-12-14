// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

// Another member joining the network rewrites the other members' rows and
// this member's route set, never its own share. With network-ref-own-share the
// plan keeps the reference and the Tasks that depend on it; without, it
// replaces them all (the old behaviour).
func TestNetworkRefOtherMemberChangeKeepsTasks(t *testing.T) {
	inventory, target, _, _ := replacementEditFixtureWith(t, nil, func(Compose) {}, nil)
	if inventory.RefOwnShareUsed(target) {
		t.Fatal("an unchanged plan must not record the own-share rule")
	}
	touched := 0
	for i, s := range target.d.Steps {
		if s.Kind != "network-ref" {
			continue
		}
		var ref NetworkReference
		if json.Unmarshal(s.Goal, &ref) != nil {
			t.Fatal("network-ref goal")
		}
		// Another member's source rows were re-pinned; no route of ours moved.
		ref.ManagedSources = append(ref.ManagedSources, NetworkSourceRef{Source: ObjectRef{Key: "network/bridge/tenant/other", Generation: 50, Revision: 51}})
		target.d.Steps[i].Goal = goal(ref)
		touched++
	}
	if touched == 0 {
		t.Fatal("the fixture has no network reference")
	}
	if !inventory.RefOwnShareUsed(target) {
		t.Fatal("a re-pinned member source is the rule's case")
	}
	count := func(b Blueprint) (replaced int) {
		changes, err := inventory.changes(b, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			if c.Action != "Keep" {
				replaced++
			}
		}
		return replaced
	}
	if count(target) == 0 {
		t.Fatal("without the feature another member's change must replace as before")
	}
	target.d.RefOwnShare = true
	if n := count(target); n != 0 {
		t.Fatal("with the feature nothing may change", n)
	}
	if plan, err := inventory.DeploySurgePlan(target, false); err != nil || plan != nil {
		t.Fatal("no replacement plan expected", plan, err)
	}
	// A new route is baked into the containers (immutable Task routes): replace.
	routed := target
	routed.d.Steps = append([]Step(nil), target.d.Steps...)
	for i, s := range routed.d.Steps {
		if s.Kind != "network-ref" {
			continue
		}
		var ref NetworkReference
		_ = json.Unmarshal(s.Goal, &ref)
		ref.Routes = append(slices.Clone(ref.Routes), mustPrefix("172.31.99.0/24"))
		routed.d.Steps[i].Goal = goal(ref)
	}
	if count(routed) == 0 {
		t.Fatal("a new route of the owner's tunnel must still replace the Tasks")
	}
	// The owner's own share changing still replaces.
	for i, s := range target.d.Steps {
		if s.Kind != "network-ref" {
			continue
		}
		var ref NetworkReference
		_ = json.Unmarshal(s.Goal, &ref)
		ref.Source.Generation++
		target.d.Steps[i].Goal = goal(ref)
	}
	if count(target) == 0 {
		t.Fatal("a change of the owner's own Bridge must still replace")
	}
}

// The committed verdict (CheckRetained) ignores Routes and other members'
// source pins with the feature off, exactly as before: only the plan under
// network-ref-own-share-v1 compares the owner's Routes.
func TestNetworkRefRoutesOnlyChangeStillPassesCheckRetained(t *testing.T) {
	_, _, ctx, source := externalFixture(t)
	ref, err := resolveNetworkReference(ctx, "tenant", "node-a", "shared-lan", NetworkBinding{"shared-lan", source})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(ref)
	var grown NetworkReference
	_ = json.Unmarshal(raw, &grown)
	grown.Routes = append(slices.Clone(grown.Routes), mustPrefix("172.31.99.0/24"))
	if err := grown.CheckRetained(ctx); err != nil {
		t.Fatal("a Routes-only change must still pass the retained check", err)
	}
	if bytes.Equal(goal(ref.planShare()), goal(grown.planShare())) {
		t.Fatal("the plan share must see the Routes")
	}
	if !bytes.Equal(goal(ref.ownShare()), goal(grown.ownShare())) {
		t.Fatal("ownShare must stay as on main")
	}
}
