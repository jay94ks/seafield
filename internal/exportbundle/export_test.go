// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

type fakeSource struct {
	recs map[string][]Record
	err  error
	log  *[]string // order of the reads and seal calls
}

func (f *fakeSource) note(s string) {
	if f.log != nil {
		*f.log = append(*f.log, s)
	}
}

func (f *fakeSource) Taken(context.Context) (uint64, uint64, error) {
	f.note("taken")
	if f.err != nil {
		return 0, 0, f.err
	}
	return 4242, 1700000000000, nil
}

func (f *fakeSource) IDs(_ context.Context, kind string) ([]string, error) {
	f.note("ids")
	if f.err != nil {
		return nil, f.err
	}
	var ids []string
	for _, r := range f.recs[kind] {
		ids = append(ids, r.OldID)
	}
	return ids, nil
}

func (f *fakeSource) List(_ context.Context, kind string) ([]Record, error) {
	f.note("list")
	if f.err != nil {
		return nil, f.err
	}
	return slices.Clone(f.recs[kind]), nil
}

// fakeSealer plays the old cluster: it holds the values and seals them with
// exportseal, as the 0.1.2.44 call does.
type fakeSealer struct {
	values map[string]string // kind/oldID -> value
	fail   bool
	calls  int
	maxReq int
	src    *fakeSource
	tamper func([]SealedBox) []SealedBox
	rev    map[string]uint64 // revision at seal time, by kind/oldID
	retag  func(call int, r SealRequest, tag string) string
}

// tagOf is the content tag the old cluster would put into the box: it depends
// on the value, not on the box.
func (f *fakeSealer) tagOf(r SealRequest, _ []byte) string {
	tag := ContentTag([]byte("test export key"), [32]byte{1}, r.Kind, r.OldID, "value", []byte(f.values[r.Kind+"/"+r.OldID]))
	if f.retag != nil {
		return f.retag(f.calls, r, tag)
	}
	return tag
}

func (f *fakeSealer) Seal(_ context.Context, recipient [32]byte, reqs []SealRequest) ([]SealedBox, error) {
	f.calls++
	if f.src != nil {
		f.src.note("seal")
	}
	f.maxReq = max(f.maxReq, len(reqs))
	if f.fail {
		return nil, errors.New("no master")
	}
	var out []SealedBox
	for _, r := range reqs {
		tag := f.tagOf(r, nil)
		box, err := exportseal.Seal(recipient, WithTag(r.AAD, tag), []byte(f.values[r.Kind+"/"+r.OldID]))
		if err != nil {
			return nil, err
		}
		out = append(out, SealedBox{Kind: r.Kind, OldID: r.OldID, OldRevision: f.rev[r.Kind+"/"+r.OldID], Box: box, Tag: tag})
	}
	if f.tamper != nil && len(out) > 1 { // only the two-value batch (secrets)
		out = f.tamper(out)
	}
	return out, nil
}

// oneVoter is the recipients of a window with a single voter whose seal key is pub.
func oneVoter(pub [32]byte) Recipients {
	return Recipients{Cluster: sampleCluster, Epoch: sampleEpoch, Voters: []Voter{{Key: sampleVoter, Seal: pub}}}
}

func newFake() (*fakeSource, *fakeSealer) {
	return &fakeSource{recs: map[string][]Record{
		"nodes":   {{OldID: "node-a", OldRevision: 3, Data: []byte(`{"name":"node-a"}`)}},
		"domains": {{OldID: "example.org", OldRevision: 7, Data: []byte(`{}`)}},
		"certs":   {{OldID: "c1", OldRevision: 8, Data: []byte(`{"domain":"example.org"}`), HasSecret: true}},
		"secrets": {{OldID: "db", OldRevision: 9, Data: []byte(`{"name":"db"}`), HasSecret: true}},
	}}, &fakeSealer{values: map[string]string{
		"certs/c1":   keyMarker,
		"secrets/db": secretMarker,
	}, rev: map[string]uint64{"certs/c1": 8, "secrets/db": 9}}
}

func TestExportSealsEverySecretAndTheCheckAgrees(t *testing.T) {
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	src, sl := newFake()
	b, facts, err := Export(context.Background(), src, sl, "bundle-x", oneVoter(pub))
	if err != nil || len(b.Items) != 4 || len(facts) != 4 {
		t.Fatal("export", err, len(b.Items))
	}
	if err := Verify(context.Background(), src, b); err != nil {
		t.Fatal(err)
	}
	for _, it := range b.Items {
		if it.Kind != "secrets" && it.Kind != "certs" {
			if len(it.Boxes) != 0 {
				t.Fatal("a sealed box on a kind without a secret")
			}
			continue
		}
		if len(it.Boxes) != 1 || it.Boxes[0].Voter != sampleVoter || b.ImportCluster != sampleCluster || b.ImportEpoch != sampleEpoch {
			t.Fatal("the box is not the voter's, or the window is not the bundle's")
		}
		p, err := exportseal.Open(priv, AAD(it, BoundID("bundle-x", sampleCluster, sampleEpoch), pub), it.Boxes[0].Sealed)
		if err != nil || (string(p) != secretMarker && string(p) != keyMarker) {
			t.Fatal("secret did not open", err)
		}
	}
	dir := filepath.Join(t.TempDir(), "o")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if bytes.Contains(raw, []byte(secretMarker)) {
		t.Fatal("plaintext in the file")
	}
}

func TestVerifyCatchesWhatChangedInTheOldCluster(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	src, sl := newFake()
	b, _, err := Export(context.Background(), src, sl, "bundle-x", oneVoter(pub))
	if err != nil {
		t.Fatal(err)
	}
	src.recs["nodes"] = append(slices.Clone(src.recs["nodes"]), Record{OldID: "node-new", Data: []byte(`{}`)})
	if err := Verify(context.Background(), src, b); !errors.Is(err, ErrBundle) {
		t.Fatal("a fact created after the export was not found", err)
	}
	src.recs["nodes"] = nil
	if err := Verify(context.Background(), src, b); !errors.Is(err, ErrBundle) {
		t.Fatal("an item without a fact was accepted", err)
	}
}

func TestExportStopsOnASourceOrSealerFailure(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	src, sl := newFake()
	sl.fail = true
	if _, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub)); !errors.Is(err, ErrSource) {
		t.Fatal("a sealer failure must stop the export", err)
	}
	src.err = errors.New("unreachable")
	if _, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub)); !errors.Is(err, ErrSource) {
		t.Fatal(err)
	}
	if err := Verify(context.Background(), src, Bundle{ID: "b"}); !errors.Is(err, ErrSource) {
		t.Fatal(err)
	}
}

func TestSealRequestsAreBatchedAndEveryBoxIsNeeded(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	src, sl := newFake()
	for i := 0; i < 2*MaxSealBatch+5; i++ {
		id := fmt.Sprint("s", i)
		src.recs["secrets"] = append(src.recs["secrets"], Record{OldID: id, Data: []byte(`{}`), HasSecret: true})
		sl.values["secrets/"+id] = "v"
	}
	if _, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub)); err != nil {
		t.Fatal(err)
	}
	if sl.maxReq > MaxSealBatch || sl.calls < 4 {
		t.Fatal("batches", sl.maxReq, sl.calls)
	}
}

// The exporter has no way to read a secret: Record carries only a flag.
func TestRecordHasNoSecretField(t *testing.T) {
	rt := reflect.TypeOf(Record{})
	for i := 0; i < rt.NumField(); i++ {
		if f := rt.Field(i); strings.Contains(f.Name, "Secret") && f.Type.Kind() != reflect.Bool || strings.Contains(f.Name, "Value") {
			t.Fatal("Record carries a secret value:", f.Name)
		}
	}
}

func TestBoxesAreMatchedByNameNotPosition(t *testing.T) {
	pub, priv, _ := exportseal.GenerateKey()
	src, sl := newFake()
	// A reordered answer is fine: it is matched by (kind, old ID).
	src.recs["secrets"] = append(src.recs["secrets"], Record{OldID: "db2", Data: []byte(`{}`), HasSecret: true})
	sl.values["secrets/db2"] = "second"
	sl.tamper = func(b []SealedBox) []SealedBox { slices.Reverse(b); return b }
	b, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range b.Items {
		if it.Kind == "secrets" {
			p, err := exportseal.Open(priv, AAD(it, BoundID("b", sampleCluster, sampleEpoch), pub), it.Boxes[0].Sealed)
			want := map[string]string{"db": secretMarker, "db2": "second"}[it.OldID]
			if err != nil || string(p) != want {
				t.Fatal("a reordered answer put a box on the wrong item", it.OldID, err)
			}
		}
	}
	for name, tamper := range map[string]func([]SealedBox) []SealedBox{
		"duplicate":  func(b []SealedBox) []SealedBox { b[1] = b[0]; return b },
		"unknown":    func(b []SealedBox) []SealedBox { b[0].OldID = "ghost"; return b },
		"wrong kind": func(b []SealedBox) []SealedBox { b[0].Kind = "certs"; return b },
		"missing":    func(b []SealedBox) []SealedBox { return b[:1] },
		"empty box":  func(b []SealedBox) []SealedBox { b[0].Box = nil; return b },
	} {
		sl.tamper = tamper
		if _, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub)); !errors.Is(err, ErrSource) {
			t.Fatal(name, "reply was accepted", err)
		}
	}
}

// The facts and the sealed values are two moments of the old cluster: a value
// whose revision moved in between fails the export with the list of items, and
// the bundle says which moment its facts are from.
func TestExportRefusesToMixTwoMoments(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	src, sl := newFake()
	b, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub))
	if err != nil || b.SnapshotIndex != 4242 || b.SnapshotAt != 1700000000000 {
		t.Fatal("the snapshot moment is not recorded", err, b.SnapshotIndex)
	}
	m, _ := b.Manifest()
	if m.SnapshotIndex != 4242 || m.SnapshotAt != 1700000000000 {
		t.Fatal("the manifest lacks the snapshot moment")
	}
	sl.rev["secrets/db"] = 10 // rotated after the snapshot
	sl.rev["certs/c1"] = 9    // renewed after the snapshot
	_, _, err = Export(context.Background(), src, sl, "b", oneVoter(pub))
	var changed *ErrChanged
	if !errors.As(err, &changed) || len(changed.Items) != 2 {
		t.Fatal("a changed value was mixed in silently", err)
	}
	got := map[Fact]bool{}
	for _, f := range changed.Items {
		got[f] = true
	}
	if !got[Fact{"secrets", "db"}] || !got[Fact{"certs", "c1"}] {
		t.Fatal("the changed items are not named", changed.Items)
	}
}

// Verify is a second read, not the snapshot again: it uses IDs (never List or
// Taken) and runs after the last Seal call.
func TestVerifyReadsAgainAfterTheSeal(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	src, sl := newFake()
	var log []string
	src.log, sl.src = &log, src
	b, _, err := Export(context.Background(), src, sl, "b", oneVoter(pub))
	if err != nil {
		t.Fatal(err)
	}
	exportDone := len(log)
	if err := Verify(context.Background(), src, b); err != nil {
		t.Fatal(err)
	}
	lastSeal := -1
	for i, e := range log {
		if e == "seal" {
			lastSeal = i
		}
	}
	if lastSeal < 0 || lastSeal >= exportDone {
		t.Fatal("no seal call in the export", log)
	}
	idsReads := 0
	for _, e := range log[exportDone:] {
		if e != "ids" {
			t.Fatal("Verify read something other than IDs after the export:", e)
		}
		idsReads++
	}
	if idsReads != len(Kinds) {
		t.Fatal("Verify did not read every kind again", idsReads)
	}
	for _, e := range log[:exportDone] {
		if e == "ids" {
			t.Fatal("Export used the second read")
		}
	}
}
