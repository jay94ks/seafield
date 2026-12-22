// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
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

// minimal-errors-set is the 0.1.0 baseline: an entry naming no feature
// applies it.
func TestIngressTreeMinimalErrorsApplies(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	raw, _ := json.Marshal(tree.MinimalErrorsValue{On: true})
	change := func() IngressTreeChange {
		return IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{{Op: tree.OpMinimalErrors, Address: "shop.example:443", Value: raw}}}
	}
	root := func() uint64 {
		book, _ := f.p.IngressTree(f.s)
		return book.Roots[IngressClusterScope]
	}
	f.apply("admin", IngressTreeChangeAction, root(), change(), state.Applied)
}

// A host block names a host of the ingress tree (X8 step 9).
func TestIngressHostBlockOnTreeHost(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	block := IngressBlockChange{Block: ingress.Block{ID: "b1", Scope: "host", Host: "app.shop.example", Response: "503"}}
	f.apply("admin", "ingress-block", 0, IngressBlockChange{Block: ingress.Block{ID: "b2", Scope: "host", Host: "app.other.example", Response: "503"}}, state.NotMet)
	f.apply("admin", "ingress-block", 0, block, state.Applied)
	// A host block on a tree host is not "target missing" (X8 step 9).
	var none ResourceProjection
	if f.p.blockTargetMissing(f.s, block.Block, none) || !f.p.blockTargetMissing(f.s, ingress.Block{Scope: "host", Host: "app.other.example"}, none) {
		t.Fatal("target missing")
	}
	for _, b := range []ingress.Block{block.Block, {ID: "b3", Scope: "tenant", Tenant: "t", Response: "503"}} {
		if used, err := commandFeatures(UserOperation{Change: Change{Action: "ingress-block", Payload: mustJSON(t, IngressBlockChange{Block: b})}}); err != nil || !used.Empty() {
			t.Fatal("a block names a baseline feature", used, err)
		}
	}
}

// A stored operation's entry is rebuilt with EntryCommand: it is the
// applied entry (its receipt is found). Every other caller of
// SignedCommand only reads the operation's shape; a new one must be listed
// here on purpose (tech lead, 2026-11-30, after #1290).
func TestRebuiltCommandsUseEntryCommand(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	raw, _ := json.Marshal(tree.MinimalErrorsValue{On: true})
	book, _ := f.p.IngressTree(f.s)
	applied := f.apply("admin", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{{Op: tree.OpMinimalErrors, Address: "shop.example:443", Value: raw}}}, state.Applied)
	var op UserOperation
	if err := json.Unmarshal([]byte(applied.Value), &op); err != nil {
		t.Fatal(err)
	}
	entry, err := EntryCommand(op)
	if err != nil || entry != applied {
		t.Fatal("entry command is not the applied entry", err)
	}
	if _, found := f.s.LookupResult(entry); !found {
		t.Fatal("receipt not found by the entry command")
	}
	allowed := map[string]int{
		"internal/cluster/control/operation.go":      3, // Valid, EntryCommand, Operation
		"internal/userauth/journal.go":               1, // record kind
		"internal/userauth/node_admission.go":        1, // key of the origin
		"internal/userauth/api/operation_methods.go": 1, // Valid
		"internal/userauth/client.go":                1, // a freshly signed operation
		"internal/userauth/compose_approval.go":      1, // the origin's identity in a local journal
		"cmd/sfcli/compose_up.go":                    1, // the submitter of the original
	}
	root := "../../.."
	got := map[string]int{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "3rd-party" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := strings.Count(string(raw), ".SignedCommand()"); n > 0 {
			rel, _ := filepath.Rel(root, path)
			got[filepath.ToSlash(rel)] = n
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, n := range got {
		if allowed[file] != n {
			t.Errorf("%s calls SignedCommand %d times (allowed %d): rebuild a stored operation's entry with EntryCommand", file, n, allowed[file])
		}
	}
}

// /.seafield is Seafield's own static path: a tree change refuses a slot at
// or under it, without naming any feature (0.1.0 baseline).
func TestIngressTreeReservesSeafield(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	static := tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, ContentType: "text/plain", Body: []byte("x")}}
	add := func(addr string) IngressTreeChange {
		return IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, addr, static)}}
	}
	root := func() uint64 {
		book, _ := f.p.IngressTree(f.s)
		return book.Roots[IngressClusterScope]
	}
	f.apply("admin", IngressTreeChangeAction, root(), add("shop.example/.seafield/new"), state.ConditionFailed)
	f.apply("admin", IngressTreeChangeAction, root(), add("shop.example/.seafield"), state.ConditionFailed)
	f.apply("admin", IngressTreeChangeAction, root(), add("shop.example/.seafieldx"), state.Applied)
	book, _ := f.p.IngressTree(f.s)
	if _, _, err := PlanIngressBook(book, IngressTreeChangeAction, add("shop.example/.seafield/plan"), root(), "admin", 1, IngressEnv{}); tree.CodeOf(err) != tree.CodeMappableReserved {
		t.Fatal("writer plan", err)
	}

	op := UserOperation{Change: Change{Action: IngressTreeChangeAction, Payload: mustJSON(t, add("shop.example/a"))}}
	if used, err := f.p.CommandFeatures(op, f.s, buildinfo.Own); err != nil || !used.Empty() {
		t.Fatal("a tree change names a baseline feature", used, err)
	}
}
