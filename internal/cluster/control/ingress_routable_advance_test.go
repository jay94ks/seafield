// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// echoRoutable is a test kind test/echo with tags 1 and 2; tag 2 cannot
// take a Config with "old" set, so such a record is held on tag 1.
type echoRoutable struct{ tag uint16 }

func (e echoRoutable) Kind() tree.Kind { return tree.Kind{Module: "test", Name: "echo", Tag: e.tag} }

func (e echoRoutable) Compile(config json.RawMessage, _ []tree.ChildRef, _ bool) (tree.Handler, []string, error) {
	var c struct{ Old bool }
	_ = json.Unmarshal(config, &c)
	if e.tag == 2 && c.Old {
		return nil, nil, errors.New("v2 has no old mode")
	}
	return nil, nil, nil
}

var (
	echoSet = uint8(250)
	echoV1  = buildinfo.Feature{Group: buildinfo.GroupIngress, Set: echoSet, Version: 1}
	echoV2  = buildinfo.Feature{Group: buildinfo.GroupIngress, Set: echoSet, Version: 2}
)

func init() {
	tree.Register(echoRoutable{1})
	tree.Register(echoRoutable{2})
}

// withEchoFeatures makes test/echo a table kind of this build for one test.
func withEchoFeatures(t *testing.T) {
	t.Helper()
	of, own := routableFeatureOf, ownFeatures
	routableFeatureOf = func(k tree.Kind) (buildinfo.Feature, bool) {
		if k.Module == "test" && k.Name == "echo" && (k.Tag == 1 || k.Tag == 2) {
			return buildinfo.Feature{Group: buildinfo.GroupIngress, Set: echoSet, Version: k.Tag}, true
		}
		return of(k)
	}
	ownFeatures = func() buildinfo.Features {
		s, _ := buildinfo.Own.Or(buildinfo.MustFeatures(echoV1, echoV2))
		return s
	}
	t.Cleanup(func() { routableFeatureOf, ownFeatures = of, own })
}

func echoPoint(t *testing.T, tr tree.Tree, host, kind, config string) string {
	t.Helper()
	id := tree.PointID(tree.PointHost, tree.Address{Host: host})
	p, ok := tr.Points[id]
	if !ok {
		t.Fatalf("no point for %s", host)
	}
	p.Routable = &tree.RoutableRef{Kind: kind, Resolved: "test/echo:v1", Config: json.RawMessage(config)}
	tr.Points[id] = p
	return id
}

// setIngressTree commits book b as it is (a fixture write).
func (f *backupCoreFixture) setIngressTree(t *testing.T, b IngressTreeState) {
	t.Helper()
	writes, code := f.p.writeIngressTree(f.s, b)
	if code != state.Applied {
		t.Fatal(code)
	}
	next, _, err := state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "tree-fixture-" + itoa64(f.s.Index()), Key: IngressTreeKey, Expected: f.s.Object(IngressTreeKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
	f.s = next
}

func (f *backupCoreFixture) advance(t *testing.T, list []IngressRoutableAdvance) state.Code {
	t.Helper()
	r := IngressRoutableAdvanceReport{Schema: 1, Type: IngressRoutableAdvanceAction, Cluster: f.p.Cluster, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Advances: list, Expected: f.s.Object(IngressTreeKey).Revision, Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, IngressRoutableAdvanceReportBytes(r))
	raw, _ := json.Marshal(r)
	cmd, err := f.p.ResolveIngressRoutableAdvanceReport(f.s, r.Owner, raw)
	if err != nil {
		t.Fatal("resolve", err)
	}
	if !cmd.Features.Has(echoV2) {
		t.Fatalf("entry features %s", cmd.Features)
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	f.s = next
	return res.Code
}

// The leader's plan moves an untagged record whose Config follows the new
// latest, holds one whose Config cannot, and leaves a tagged one; the FSM
// applies the move once, refuses it again, and refuses a held record.
func TestIngressRoutableAdvance(t *testing.T) {
	withEchoFeatures(t)
	f := newBackupCore(t)
	for i, host := range []string{"a.example", "b.example", "c.example"} {
		f.apply("dom-"+itoa64(uint64(i)), IngressTreeChangeAction, uint64(i), IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, host, tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})}}, state.Applied)
	}
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	book.Tree = book.Tree.Clone()
	follows := echoPoint(t, book.Tree, "a.example", "test/echo", `{}`)
	held := echoPoint(t, book.Tree, "b.example", "test/echo", `{"Old":true}`)
	echoPoint(t, book.Tree, "c.example", "test/echo:v1", `{}`)
	f.setIngressTree(t, book)

	// Only v1 everywhere: nothing to do.
	if plan, err := f.p.PlanIngressRoutables(f.s, buildinfo.MustFeatures(echoV1)); err != nil || len(plan.Advances)+len(plan.Held) != 0 {
		t.Fatal(plan, err)
	}
	cluster := buildinfo.MustFeatures(echoV1, echoV2)
	plan, err := f.p.PlanIngressRoutables(f.s, cluster)
	if err != nil || len(plan.Advances) != 1 || plan.Advances[0] != (IngressRoutableAdvance{Point: follows, From: "test/echo:v1", To: "test/echo:v2"}) || len(plan.Held) != 1 || plan.Held[0].Point != held || plan.Held[0].Address != "b.example" {
		t.Fatalf("%+v %v", plan, err)
	}
	if code := f.advance(t, plan.Advances); code != state.Applied {
		t.Fatal(code)
	}
	after, err := f.p.IngressTree(f.s)
	if err != nil || after.Tree.Points[follows].Routable.Resolved != "test/echo:v2" || after.Tree.Points[follows].Routable.Kind != "test/echo" || after.Last == nil || len(after.Last.Advance) != 1 || after.Roots[IngressClusterScope] != after.Revision {
		t.Fatalf("%+v %v", after.Last, err)
	}
	if used, ok := f.s.FeaturesUsed(); !ok || !used.Has(echoV2) {
		t.Fatalf("features used %s", used)
	}
	// The same move again no longer matches; a held record is refused.
	if code := f.advance(t, plan.Advances); code != state.ConditionFailed {
		t.Fatal("repeat", code)
	}
	if code := f.advance(t, []IngressRoutableAdvance{{Point: held, From: "test/echo:v1", To: "test/echo:v2"}}); code != state.ConditionFailed {
		t.Fatal("held", code)
	}
	if plan, _ := f.p.PlanIngressRoutables(f.s, cluster); len(plan.Advances) != 0 || len(plan.Held) != 1 {
		t.Fatalf("after %+v", plan)
	}
}

// A report whose entry lacks the new tag's feature is not the report's
// entry (the leader writes them from the report itself).
func TestIngressRoutableAdvanceEntryFeatures(t *testing.T) {
	withEchoFeatures(t)
	r := IngressRoutableAdvanceReport{Schema: 1, Type: IngressRoutableAdvanceAction, Advances: []IngressRoutableAdvance{{Point: "p", From: "test/echo:v1", To: "test/echo:v2"}}, Epoch: 1, At: 1}
	cmd, err := r.Command()
	if err != nil || !cmd.Features.Has(echoV2) || !isIngressRoutableAdvance(cmd) {
		t.Fatal(cmd.Features, err)
	}
	// Moving to a baseline tag is never a report.
	r.Advances[0].To = tree.KindHost.String()
	if _, err := r.Command(); err == nil {
		t.Fatal("baseline advance accepted")
	}
}
