// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func routableOp(t *testing.T, kind, resolved string) tree.Op {
	t.Helper()
	raw, err := json.Marshal(tree.RoutableValue{Kind: tree.PointHost, Routable: &tree.RoutableRef{Kind: kind, Resolved: resolved}})
	if err != nil {
		t.Fatal(err)
	}
	return tree.Op{Op: tree.OpRoutableSet, Address: "a.example", Value: raw}
}

func resolvedOf(t *testing.T, op tree.Op) string {
	t.Helper()
	var rv tree.RoutableValue
	if err := json.Unmarshal(op.Value, &rv); err != nil {
		t.Fatal(err)
	}
	return rv.Routable.Resolved
}

func TestBaselineRoutablesUseNoFeature(t *testing.T) {
	for _, k := range []tree.Kind{tree.KindHost, tree.KindPath, tree.KindRegistry, tree.KindACME} {
		if _, uses, err := RoutableFeature(k); uses || err != nil {
			t.Fatalf("%s: uses=%v err=%v", k, uses, err)
		}
	}
	// A tag after the baseline is a feature this build's table lacks.
	if _, _, err := RoutableFeature(tree.KindHost.With(2)); !errors.Is(err, ErrRoutableFeature) {
		t.Fatalf("ingress/host:v2: %v", err)
	}
}

func TestResolveIngressRoutablesBaseline(t *testing.T) {
	v := IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{
		routableOp(t, "registry/forward", ""),
		routableOp(t, "ingress/path:v1", ""),
		{Op: tree.OpEnable, Address: "a.example"},
	}}
	if err := ResolveIngressRoutables(&v, buildinfo.Features{}); err != nil {
		t.Fatal(err)
	}
	if got := resolvedOf(t, v.Ops[0]); got != "registry/forward:v1" {
		t.Fatalf("latest: %s", got)
	}
	if got := resolvedOf(t, v.Ops[1]); got != "ingress/path:v1" {
		t.Fatalf("exact: %s", got)
	}
	used, err := IngressChangeFeatures(v)
	if err != nil || !used.Empty() {
		t.Fatalf("baseline change uses %s (%v)", used, err)
	}
	// A writer's Resolved that disagrees with latest is refused.
	bad := IngressTreeChange{Ops: []tree.Op{routableOp(t, "registry/forward", "registry/forward:v2")}}
	if err := ResolveIngressRoutables(&bad, buildinfo.Features{}); err == nil {
		t.Fatal("stale resolved accepted")
	}
	// A family with no baseline and no feature has no latest.
	none := IngressTreeChange{Ops: []tree.Op{routableOp(t, "coderunner/scheduler", "")}}
	if err := ResolveIngressRoutables(&none, buildinfo.Features{}); err == nil {
		t.Fatal("unknown family resolved")
	}
}

func TestCheckStoredRoutables(t *testing.T) {
	point := func(kind, resolved string) tree.Tree {
		return tree.Tree{Points: map[string]tree.Point{"p": {ID: "p", Routable: &tree.RoutableRef{Kind: kind, Resolved: resolved}}}}
	}
	for _, c := range []struct {
		kind, resolved string
		ok             bool
	}{
		{"ingress/host", "ingress/host:v1", true},
		{"acme/challenge:v1", "acme/challenge:v1", true},
		{"ingress/host", "", false},
		{"ingress/host", "ingress/path:v1", false},
		{"ingress/host:v1", "ingress/host:v2", false},
		{"ingress/host", "ingress/host:v2", false}, // not in this build
	} {
		if err := checkStoredRoutables(point(c.kind, c.resolved)); (err == nil) != c.ok {
			t.Fatalf("%s → %s: %v", c.kind, c.resolved, err)
		}
	}
}

func TestIngressRoutableAdvancesBaseline(t *testing.T) {
	tr := tree.Tree{Points: map[string]tree.Point{
		"a": {ID: "a", Routable: &tree.RoutableRef{Kind: "registry/forward", Resolved: "registry/forward:v1"}},
		"b": {ID: "b", Routable: &tree.RoutableRef{Kind: "ingress/host:v1", Resolved: "ingress/host:v1"}},
	}}
	if got := IngressRoutableAdvances(tr, buildinfo.Features{}); len(got) != 0 {
		t.Fatalf("baseline advanced: %v", got)
	}
}

func TestLatestRoutableReadsClusterFeatures(t *testing.T) {
	// Set numbers this build does not name never match a family, so a
	// cluster feature only moves latest once the table names its set.
	unknown := buildinfo.MustFeatures(buildinfo.Feature{Group: buildinfo.GroupIngress, Set: 9, Version: 2})
	if k, ok := LatestRoutable(tree.Kind{Module: "registry", Name: "forward"}, unknown); !ok || k != tree.KindRegistry {
		t.Fatalf("latest %s %v", k, ok)
	}
}
