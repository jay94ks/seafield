// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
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
	if a.Sealed != nil {
		f.sealed[a.Kind+"/"+a.OldID] = a.Sealed
	}
	if bytes.Contains(a.Data, []byte(secretMarker)) || bytes.Contains(a.Sealed, []byte(secretMarker)) {
		f.plain = true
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
		if it.Sealed != nil && !bytes.Equal(tg.sealed[it.Kind+"/"+it.OldID], it.Sealed) {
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
	if itemDigest(a, false) != itemDigest(c, false) {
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
