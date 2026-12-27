// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeTarget struct {
	adopted   map[string]map[string]Adopted
	calls     []string
	refuse    string // "kind/id" the target refuses
	blank     string // "kind/id" adopted but no ID returned
	sealed    map[string][]byte
	plain     bool
	adoptions []Adoption
}

func (f *fakeTarget) Adopted(_ context.Context, kind string) (map[string]Adopted, error) {
	out := map[string]Adopted{}
	for k, v := range f.adopted[kind] {
		out[k] = v
	}
	return out, nil
}

func (f *fakeTarget) Adopt(_ context.Context, a Adoption) (string, error) {
	if a.Kind+"/"+a.OldID == f.refuse {
		return "", errors.New("native directory not found")
	}
	f.calls = append(f.calls, a.Kind+"/"+a.OldID)
	f.adoptions = append(f.adoptions, a)
	if f.sealed == nil {
		f.sealed = map[string][]byte{}
	}
	if len(a.Boxes) != 0 {
		f.sealed[a.Kind+"/"+a.OldID] = a.Boxes[0].Sealed
		if a.ImportCluster != sampleCluster || a.ImportEpoch != sampleEpoch {
			f.plain = true // the window must travel with the boxes
		}
	}
	if bytes.Contains(a.Data, []byte(secretMarker)) {
		f.plain = true
	}
	for _, x := range a.Boxes {
		if bytes.Contains(x.Sealed, []byte(secretMarker)) {
			f.plain = true
		}
	}
	if f.adopted == nil {
		f.adopted = map[string]map[string]Adopted{}
	}
	if f.adopted[a.Kind] == nil {
		f.adopted[a.Kind] = map[string]Adopted{}
	}
	id := "new-" + a.OldID
	if a.Kind+"/"+a.OldID == f.blank {
		id = ""
	}
	f.adopted[a.Kind][a.OldID] = Adopted{a.Digest, id}
	return id, nil
}

func TestImportIsOrderedIdempotentAndResumable(t *testing.T) {
	b, _ := sampleBundle(t)
	tg := &fakeTarget{refuse: "certs/c1"}
	steps, err := Import(context.Background(), tg, b)
	if !errors.Is(err, ErrImport) || len(steps) != 6 {
		t.Fatal("a refusal must stop the import", err)
	}
	if got := bytes.Join([][]byte{[]byte(tg.calls[0]), []byte(tg.calls[1]), []byte(tg.calls[2])}, []byte(",")); string(got) != "nodes/node-a,storage/hdd,domains/example.org" || len(tg.calls) != 3 {
		t.Fatal("order or stop point", tg.calls)
	}
	// The target is fixed; running again continues, adopting nothing twice.
	tg.refuse = ""
	if _, err := Import(context.Background(), tg, b); err != nil {
		t.Fatal(err)
	}
	if len(tg.calls) != 6 {
		t.Fatal("resume repeated or missed an adopt", tg.calls)
	}
	// A third run changes nothing.
	if _, err := Import(context.Background(), tg, b); err != nil || len(tg.calls) != 6 {
		t.Fatal("not idempotent", err, tg.calls)
	}
	// The target got each box byte for byte, and no plaintext.
	if tg.plain || len(tg.sealed) != 2 {
		t.Fatal("plaintext reached the target or a box is missing", tg.plain, len(tg.sealed))
	}
	for _, it := range b.Items {
		if len(it.Boxes) != 0 && !bytes.Equal(tg.sealed[it.Kind+"/"+it.OldID], it.Boxes[0].Sealed) {
			t.Fatal("the box was changed on the way")
		}
	}
}

// The importer is a client of the leader's adopt handler: it never opens a box
// and never holds the import private key.
func TestImportNeverTouchesExportseal(t *testing.T) {
	raw, err := os.ReadFile("import.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "exportseal") {
		t.Fatal("import.go refers to exportseal")
	}
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if strings.HasSuffix(f.Name(), "_test.go") || !strings.HasSuffix(f.Name(), ".go") {
			continue
		}
		src, _ := os.ReadFile(f.Name())
		if strings.Contains(string(src), "exportseal.Open(") {
			t.Fatal(f.Name(), "opens a box")
		}
	}
}

func TestPlanChangesNothingAndRefusesAForeignAdoption(t *testing.T) {
	b, _ := sampleBundle(t)
	tg := &fakeTarget{}
	steps, err := Plan(context.Background(), tg, b)
	if err != nil || len(steps) != 6 || len(tg.calls) != 0 {
		t.Fatal(err, len(steps), tg.calls)
	}
	tg.adopted = map[string]map[string]Adopted{"nodes": {"node-a": {Digest: "other-digest"}}}
	if _, err := Plan(context.Background(), tg, b); !errors.Is(err, ErrImport) {
		t.Fatal("an item adopted from another export was accepted", err)
	}
	tg.adopted = map[string]map[string]Adopted{"nodes": {"ghost": {Digest: "x"}}}
	if _, err := Plan(context.Background(), tg, b); !errors.Is(err, ErrImport) {
		t.Fatal("an adopted ID that is not in the bundle was accepted", err)
	}
}

// The digest an Adoption carries is recomputable from the Adoption alone, and
// equals the manifest's entry digest of the same item.
func TestAdoptionDigestIsTheManifestEntryDigest(t *testing.T) {
	b, _ := sampleBundle(t)
	m, _ := b.Manifest()
	byKey := map[[2]string]string{}
	for _, e := range m.Entries {
		byKey[[2]string{e.Kind, e.OldID}] = e.Digest
	}
	tg := &fakeTarget{}
	if _, err := Import(context.Background(), tg, b); err != nil {
		t.Fatal(err)
	}
	if len(tg.adoptions) != len(b.Items) {
		t.Fatal("adoptions", len(tg.adoptions))
	}
	for _, a := range tg.adoptions {
		if a.Digest != byKey[[2]string{a.Kind, a.OldID}] || AdoptionDigest(a) != a.Digest {
			t.Fatal("digest is not recomputable from the adoption", a.Kind, a.OldID)
		}
		a.Data = []byte(`{"changed":true}`)
		if AdoptionDigest(a) == byKey[[2]string{a.Kind, a.OldID}] {
			t.Fatal("changed Data kept the digest")
		}
	}
}

// The import reports the old to new ID pair of every item, adopted now or
// before, so the mapping check can list them (a certificate's ID changes shape).
func TestImportReportsTheNewIDOfEveryItem(t *testing.T) {
	b, _ := sampleBundle(t)
	tg := &fakeTarget{refuse: "apps/web"}
	if _, err := Import(context.Background(), tg, b); err == nil {
		t.Fatal("fixture: the last item should have been refused")
	}
	tg.refuse = ""
	steps, err := Import(context.Background(), tg, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.NewID != "new-"+s.OldID {
			t.Fatalf("%s/%s has new ID %q (action %s)", s.Kind, s.OldID, s.NewID, s.Action)
		}
	}
}

func TestImportRefusesABlankNewID(t *testing.T) {
	b, _ := sampleBundle(t)
	tg := &fakeTarget{blank: "domains/example.org"}
	steps, err := Import(context.Background(), tg, b)
	if !errors.Is(err, ErrImport) {
		t.Fatal("a blank new ID was accepted", err)
	}
	for _, s := range steps {
		if s.Action == "adopt" && s.NewID == "" && s.Kind != "domains" && s.Kind != "certs" && s.Kind != "secrets" && s.Kind != "apps" {
			t.Fatal("an item before the blank one has no ID", s.Kind)
		}
	}
	if len(tg.calls) != 3 {
		t.Fatal("the import went on after a blank ID", tg.calls)
	}
}

func TestImportAdoptsShallowerItemsFirstWhateverTheOldIDs(t *testing.T) {
	// "a" is a child of "z": by old ID it would come first.
	b := Bundle{ID: "b1", Items: []Item{
		{Kind: "group", OldID: "/a", OldRevision: 1, Data: []byte(`{"p":"z"}`), Depth: 2},
		{Kind: "group", OldID: "/z", OldRevision: 1, Data: []byte(`{"p":""}`), Depth: 1},
		{Kind: "group", OldID: "/b", OldRevision: 1, Data: []byte(`{"p":"z"}`), Depth: 2},
	}}
	ft := &fakeTarget{}
	steps, err := Import(context.Background(), ft, b)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range steps {
		order = append(order, s.OldID)
	}
	if !slices.Equal(order, []string{"/z", "/a", "/b"}) {
		t.Fatalf("order = %v", order)
	}
}

func TestDepthIsNotPartOfTheDigestAndSurvivesTheFiles(t *testing.T) {
	a := Item{Kind: "group", OldID: "/x", OldRevision: 1, Data: []byte(`{}`), Depth: 1}
	c := a
	c.Depth = 5
	if itemDigest(a) != itemDigest(c) {
		t.Fatal("Depth changed the digest")
	}
	dir := filepath.Join(t.TempDir(), "b")
	if err := Write(dir, Bundle{ID: "b1", Items: []Item{a}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := Read(dir)
	if err != nil || len(got.Items) != 1 || got.Items[0].Depth != 1 {
		t.Fatalf("items = %+v err %v", got.Items, err)
	}
	if err := Write(filepath.Join(t.TempDir(), "c"), Bundle{ID: "b1", Items: []Item{{Kind: "group", OldID: "/x", OldRevision: 1, Data: []byte(`{}`), Depth: MaxDepth + 1}}}); err == nil {
		t.Fatal("a depth over the maximum was written")
	}
}

// replacingTarget is a fakeTarget for kinds that take a changed item and a
// removal the way the new cluster does: only when Replaces is the digest it
// recorded.
type replacingTarget struct {
	fakeTarget
	kinds map[string]bool
}

func (r *replacingTarget) CanReplace(kind string) bool { return r.kinds[kind] }

func (r *replacingTarget) Adopt(ctx context.Context, a Adoption) (string, error) {
	// What every adopt command does first, a removal's too.
	if a.Digest != AdoptionDigest(a) {
		return "", errors.New("the request does not match its digest")
	}
	if a.Replaces != "" {
		have, ok := r.adopted[a.Kind][a.OldID]
		if !ok || have.Digest != a.Replaces {
			return "", errors.New("replaces a digest that is not the recorded one")
		}
		if len(a.Data) == 0 {
			delete(r.adopted[a.Kind], a.OldID)
			r.calls = append(r.calls, "remove "+a.Kind+"/"+a.OldID)
			return have.NewID, nil
		}
		delete(r.adopted[a.Kind], a.OldID)
	}
	return r.fakeTarget.Adopt(ctx, a)
}

// A bundle taken again after the first import: what changed is replaced under
// the digest recorded, what is gone is removed (later kinds first), what is the
// same is skipped.
func TestASecondExportReplacesChangesAndRemovesWhatIsGone(t *testing.T) {
	first, _ := sampleBundle(t)
	tg := &replacingTarget{kinds: map[string]bool{}}
	for _, it := range first.Items {
		tg.kinds[it.Kind] = true
	}
	if _, err := Import(context.Background(), tg, first); err != nil {
		t.Fatal(err)
	}
	firstDigests := map[string]string{}
	for k, v := range tg.adopted {
		for id, a := range v {
			firstDigests[k+"/"+id] = a.Digest
		}
	}
	// The second export: the first item changed, the last one is gone.
	second := first
	second.Items = slices.Clone(first.Items)
	second.ID = "second-bundle"
	gone := second.Items[len(second.Items)-1]
	second.Items = second.Items[:len(second.Items)-1]
	changed := &second.Items[0]
	changed.Data = []byte(strings.Replace(string(changed.Data), "}", `,"more":1}`, 1))
	changed.OldRevision++
	tg.calls = nil
	steps, err := Plan(context.Background(), tg, second)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, s := range steps {
		actions = append(actions, s.Action+" "+s.Kind+"/"+s.OldID)
	}
	if steps[0].Action != "replace" || steps[0].Replaces != firstDigests[steps[0].Kind+"/"+steps[0].OldID] || steps[len(steps)-1].Action != "remove" || steps[len(steps)-1].OldID != gone.OldID {
		t.Fatalf("plan = %v", actions)
	}
	if len(tg.calls) != 0 {
		t.Fatalf("Plan changed something: %v", tg.calls)
	}
	if _, err = Import(context.Background(), tg, second); err != nil {
		t.Fatal(err)
	}
	if _, ok := tg.adopted[gone.Kind][gone.OldID]; ok {
		t.Fatal("the item that is gone was not removed")
	}
	// Run again: nothing is left to do.
	again, err := Plan(context.Background(), tg, second)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range again {
		if s.Action != "skip" {
			t.Fatalf("a second run still has %s %s/%s", s.Action, s.Kind, s.OldID)
		}
	}
}

// A target that cannot take a changed or removed item of a kind stops the plan
// before anything is adopted, naming the item (the plan used to refuse every
// such bundle).
func TestAKindTheTargetCannotReplaceRefusesThePlanNamingTheItem(t *testing.T) {
	b, _ := sampleBundle(t)
	tg := &replacingTarget{kinds: map[string]bool{}}
	tg.adopted = map[string]map[string]Adopted{b.Items[0].Kind: {b.Items[0].OldID: {Digest: "older"}}}
	_, err := Plan(context.Background(), tg, b)
	if !errors.Is(err, ErrImport) || !strings.Contains(err.Error(), b.Items[0].Kind+"/"+b.Items[0].OldID) || !strings.Contains(err.Error(), "cannot yet take a changed") {
		t.Fatalf("err = %v", err)
	}
	tg.adopted = map[string]map[string]Adopted{"nodes": {"ghost": {Digest: "x"}}}
	if _, err = Plan(context.Background(), tg, b); !errors.Is(err, ErrImport) || !strings.Contains(err.Error(), "nodes/ghost") {
		t.Fatalf("err = %v", err)
	}
}

// A removal asks for nothing but the item and the digest it takes away.
func TestARemovalCarriesNoDataAndReplacesIsNotInTheDigest(t *testing.T) {
	a := Adoption{Kind: "nodes", OldID: "n", OldRevision: 3, Data: []byte(`{"a":1}`)}
	with := a
	with.Replaces = "older"
	if AdoptionDigest(a) != AdoptionDigest(with) {
		t.Fatal("Replaces changed the digest of the item")
	}
}

// switchingTarget is a new cluster beside a running old one: while standby it
// answers every volume with ErrLater.
type switchingTarget struct {
	*fakeTarget
	standby bool
}

func (s *switchingTarget) Adopt(ctx context.Context, a Adoption) (string, error) {
	if s.standby && a.Kind == "volumes" {
		return "", fmt.Errorf("%w: standby", ErrLater)
	}
	return s.fakeTarget.Adopt(ctx, a)
}

// Volumes, hosted registries and apps wait for the switch while every other kind goes on, and the
// same import afterwards does exactly what was left.
func TestImportLeavesVolumesAndAppsForAfterTheSwitch(t *testing.T) {
	var items []Item
	var other, waiting []string
	for _, kind := range ImportOrder() {
		ids := []string{"one", "two"}
		if kind == "registries" {
			ids = []string{"hosted/one", "external/two"}
		}
		for _, id := range ids {
			items = append(items, Item{Kind: kind, OldID: id, OldRevision: 1, Data: []byte(`{}`)})
			if kind == "volumes" || kind == "apps" || kind == "registries" && strings.HasPrefix(id, "hosted/") {
				waiting = append(waiting, kind+"/"+id)
			} else {
				other = append(other, kind+"/"+id)
			}
		}
	}
	dir := filepath.Join(t.TempDir(), "b")
	if err := Write(dir, Bundle{ID: "b1", ImportCluster: sampleCluster, ImportEpoch: sampleEpoch, Items: items}); err != nil {
		t.Fatal(err)
	}
	b, _, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	tg := &switchingTarget{&fakeTarget{}, true}
	steps, err := Import(context.Background(), tg, b)
	if err != nil {
		t.Fatal(err)
	}
	var later []string
	for _, s := range steps {
		if s.Action == "later" {
			later = append(later, s.Kind+"/"+s.OldID)
		}
	}
	if !slices.Equal(tg.calls, other) || !slices.Equal(later, waiting) {
		t.Fatalf("calls=%q later=%q", tg.calls, later)
	}
	tg.standby, tg.calls = false, nil
	if _, err := Import(context.Background(), tg, b); err != nil || !slices.Equal(tg.calls, waiting) {
		t.Fatalf("after the switch: calls=%q %v", tg.calls, err)
	}
	// Any other refusal still stops the import.
	stopped := &switchingTarget{&fakeTarget{refuse: "volumes/one"}, false}
	if _, err := Import(context.Background(), stopped, b); !errors.Is(err, ErrImport) || slices.Contains(stopped.calls, "apps/one") {
		t.Fatal(err, stopped.calls)
	}
}

// A record of a domain is refused in the plan, by name, when the bundle has no
// such domain: the check never skips it.
func TestPlanRefusesRecordsOfADomainNotInTheBundle(t *testing.T) {
	b := Bundle{ID: "b", Items: []Item{{Kind: "dns-records", OldID: "shop.example", OldRevision: 1, Data: []byte(`{"Domain":"shop.example"}`)}}}
	_, err := Plan(context.Background(), &fakeTarget{}, b)
	if err == nil || !strings.Contains(err.Error(), "dns-records/shop.example") || !strings.Contains(err.Error(), "domain that is not in this bundle (domains/shop.example)") {
		t.Fatalf("plan: %v", err)
	}
}

func TestPlanProblemsReturnsEveryStoppingItemAndPlanTheFirstOnly(t *testing.T) {
	b, _ := sampleBundle(t)
	if len(b.Items) < 2 {
		t.Fatal("the sample bundle needs two items")
	}
	have := map[string]map[string]Adopted{}
	for _, it := range b.Items {
		if have[it.Kind] == nil {
			have[it.Kind] = map[string]Adopted{}
		}
		have[it.Kind][it.OldID] = Adopted{Digest: "other", NewID: it.OldID}
	}
	tgt := &fakeTarget{adopted: have}
	steps, problems, err := PlanProblems(context.Background(), tgt, b)
	if err != nil || len(problems) != len(b.Items) {
		t.Fatalf("problems=%d items=%d err=%v", len(problems), len(b.Items), err)
	}
	for _, p := range problems {
		if !errors.Is(p, ErrImport) {
			t.Fatalf("problem %v is not an ErrImport", p)
		}
	}
	if len(steps) != 0 || len(tgt.calls) != 0 {
		t.Fatalf("steps=%v calls=%v", steps, tgt.calls)
	}
	one, err := Plan(context.Background(), tgt, b)
	if one != nil || err == nil || err.Error() != problems[0].Error() {
		t.Fatalf("plan = %v, %v; first problem %v", one, err, problems[0])
	}
}
