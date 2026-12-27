// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"context"
	"slices"
	"testing"
)

type itemTarget map[string]map[string]Adopted

func (t itemTarget) Adopted(_ context.Context, kind string) (map[string]Adopted, error) {
	return t[kind], nil
}
func (t itemTarget) Adopt(context.Context, Adoption) (string, error) { return "", nil }
func (t itemTarget) CanReplaceItem(kind, oldID string) bool {
	return kind == "registries" && oldID == "sources-off/tenant"
}

func TestARemovalOfASingleReplaceableItemRunsInItsKindsPlace(t *testing.T) {
	b := Bundle{ID: "bundle-1", ImportCluster: [32]byte{1}, ImportEpoch: 1, Items: []Item{{Kind: "apps", OldID: "tenant/app", OldRevision: 1, Data: []byte(`{}`)}}}
	target := itemTarget{"registries": {"sources-off/tenant": {Digest: "d"}}}
	steps, err := Plan(context.Background(), target, b)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range steps {
		got = append(got, s.Action+" "+s.Kind)
	}
	if want := []string{"remove registries", "adopt apps"}; !slices.Equal(got, want) {
		t.Fatalf("steps %v, want %v", got, want)
	}
}

type networkAppTarget struct{ itemTarget }

func (networkAppTarget) CanReplace(kind string) bool { return kind == "networks" || kind == "apps" }

// What a later export no longer carries is removed last and the later kinds
// first: an app goes before the network it was attached to.
func TestAppsAreRemovedBeforeTheNetworksTheyWereAttachedTo(t *testing.T) {
	b := Bundle{ID: "bundle-1", ImportCluster: [32]byte{1}, ImportEpoch: 1}
	target := networkAppTarget{itemTarget{"networks": {"tenant/net": {Digest: "n"}}, "apps": {"tenant/app": {Digest: "a"}}}}
	steps, err := Plan(context.Background(), target, b)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range steps {
		got = append(got, s.Action+" "+s.Kind)
	}
	if want := []string{"remove apps", "remove networks"}; !slices.Equal(got, want) {
		t.Fatalf("steps %v, want %v", got, want)
	}
}
