// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// The build items the release wrote become the adoption payloads: the item
// beside its definition with the storage roots of the new cluster, and the
// item alone when it is taken back.
func TestBuildAdoptionPayloads(t *testing.T) {
	b, _, err := exportbundle.Read(crossLineBundle)
	if err != nil {
		t.Fatal(err)
	}
	roots := func(_ string, name control.BuildRootName) (imagebuild.NodeRoot, error) {
		return imagebuild.NodeRoot{Node: "id-" + name.Node, Root: nodestorage.Reference{Node: "id-" + name.Node, ID: name.Root}}, nil
	}
	seen := 0
	for _, it := range b.Items {
		if it.Kind != "image-build-policies" && it.Kind != "image-build-contexts" {
			continue
		}
		seen++
		a := exportbundle.Adoption{Kind: it.Kind, OldID: it.OldID, Data: it.Data}
		action, payload, err := buildAdoption(a, roots)
		if err != nil {
			t.Fatal(err)
		}
		switch p := payload.(type) {
		case control.ImageBuildPolicyAdopt:
			if action != control.AdoptImageBuildPolicyAction || p.Spec == nil || p.Spec.Tenant != it.OldID || len(p.Spec.Nodes) == 0 || p.Spec.Nodes[0].Node != "id-node-a" || p.Spec.Registry == "" || p.Spec.Concurrency == 0 {
				t.Errorf("policy: %s %+v", action, p.Spec)
			}
		case control.ImageBuildContextAdopt:
			if action != control.AdoptImageBuildContextAction || p.Spec == nil || p.Spec.Tenant+"/"+p.Spec.ID != it.OldID || p.Spec.Root.Node != "id-node-a" || p.Spec.Repository == "" {
				t.Errorf("context: %s %+v", action, p.Spec)
			}
		}
		if _, _, err := buildAdoption(a, func(string, control.BuildRootName) (imagebuild.NodeRoot, error) {
			return imagebuild.NodeRoot{}, errors.New("not adopted")
		}); err == nil {
			t.Errorf("%s: a missing root was not refused", it.Kind)
		}
		a.Data = nil
		if _, payload, err = buildAdoption(a, nil); err != nil || payload == nil {
			t.Errorf("%s: take back: %v", it.Kind, err)
		}
	}
	if seen != 2 {
		t.Fatalf("%d build items", seen)
	}
}
