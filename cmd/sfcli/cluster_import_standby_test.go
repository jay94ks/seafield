// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func runGuard(f *fakeNew, id string, index uint64, allowFirst bool) (string, error) {
	return runGuardAt(f, id, index, 0, allowFirst)
}

func runGuardAt(f *fakeNew, id string, index, at uint64, allowFirst bool) (string, error) {
	var out bytes.Buffer
	err := guardBundle(context.Background(), &out, f, id, index, at, allowFirst)
	return out.String(), err
}

// A cluster that never waited is not checked and nothing is noted.
func TestGuardIgnoresAClusterThatNeverWaited(t *testing.T) {
	f := &fakeNew{}
	if _, err := runGuard(f, "b1", 10, false); err != nil || len(f.notes) != 0 {
		t.Fatalf("%v %v", err, f.notes)
	}
}

// While the cluster waits, each run notes its bundle; the same bundle again
// (a resumed run) goes on, an older one stops the import by name.
func TestGuardNotesTheBundleWhileTheClusterWaits(t *testing.T) {
	f := &fakeNew{phase: control.StandbyWaiting}
	if _, err := runGuard(f, "b1", 10, false); err != nil {
		t.Fatal(err)
	}
	if _, err := runGuard(f, "b1", 10, false); err != nil {
		t.Fatalf("a resumed run: %v", err)
	}
	if out, err := runGuard(f, "b2", 20, false); err != nil || !strings.Contains(out, "bundle noted last: b1 (snapshot index 10)") {
		t.Fatalf("%v %q", err, out)
	}
	if _, err := runGuard(f, "b0", 5, false); err == nil || !strings.Contains(err.Error(), "older than the bundle imported last") {
		t.Fatalf("an older bundle: %v", err)
	}
	if f.noted.First != "b1" || f.noted.Last != "b2" || f.noted.LastIndex != 20 {
		t.Fatalf("%+v", f.noted)
	}
}

// After the switch the first bundle of a cluster with one bundle noted is
// refused before anything is written; the last one goes through, again and
// again; --allow-first-bundle lifts only that refusal; an older one never goes.
func TestGuardAfterTheSwitchWantsTheLastExport(t *testing.T) {
	one := func() *fakeNew {
		return &fakeNew{phase: control.StandbySwitched, noted: control.StandbyImports{First: "b1", Last: "b1", LastIndex: 10}}
	}
	f := one()
	if _, err := runGuard(f, "b1", 10, false); err == nil || !strings.Contains(err.Error(), "bundle of the first import") || len(f.calls) != 0 || len(f.notes) != 0 {
		t.Fatalf("the first bundle after the switch: %v", err)
	}
	if _, err := runGuard(one(), "b1", 10, true); err != nil {
		t.Fatalf("with --allow-first-bundle: %v", err)
	}
	two := &fakeNew{phase: control.StandbySwitched, noted: control.StandbyImports{First: "b1", Last: "b2", LastIndex: 20}}
	for _, again := range []bool{false, false} { // the last bundle, and its resumed run
		if _, err := runGuard(two, "b2", 20, again); err != nil {
			t.Fatalf("the last bundle: %v", err)
		}
	}
	if _, err := runGuard(two, "b3", 30, false); err != nil {
		t.Fatalf("a newer bundle: %v", err)
	}
	if _, err := runGuard(two, "b1", 10, true); err == nil || !strings.Contains(err.Error(), "older than the bundle imported last") {
		t.Fatalf("an older bundle, even with the flag: %v", err)
	}
	if len(two.notes) != 0 {
		t.Fatalf("nothing is noted after the switch: %v", two.notes)
	}
}

// A switched cluster with no bundle noted has nothing to compare with.
func TestGuardAfterTheSwitchWithNothingNoted(t *testing.T) {
	if _, err := runGuard(&fakeNew{phase: control.StandbySwitched}, "b1", 10, false); err != nil {
		t.Fatal(err)
	}
}

// A hosted registry with a life of its own keeps its images in a folder this
// build does not take over: the check refuses it by name, and a life of zero
// (or an external registry) passes.
func TestCheckItemsRefusesAHostedRegistryWithALife(t *testing.T) {
	item := func(oldID, data string) exportbundle.Bundle {
		return exportbundle.Bundle{Items: []exportbundle.Item{{Kind: "registries", OldID: oldID, Data: []byte(data)}}}
	}
	if err := checkItems(item("hosted/shop/reg", `{"Type":"hosted","Spec":{},"Life":7}`)); err == nil || !strings.Contains(err.Error(), "hosted/shop/reg") || !strings.Contains(err.Error(), "registry-7") {
		t.Fatalf("a life: %v", err)
	}
	for _, data := range []string{`{"Type":"hosted","Spec":{}}`, `{"Type":"hosted","Spec":{},"Life":0}`, `{"Type":"external","Life":7}`} {
		if err := checkItems(item("hosted/shop/reg", data)); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
	}
}

// The refusal of the first bundle says when it was exported and how long ago.
func TestGuardRefusalSaysWhenTheBundleWasExported(t *testing.T) {
	was := importNow
	importNow = func() time.Time { return time.Date(2026, 12, 30, 3, 10, 0, 0, time.UTC) }
	defer func() { importNow = was }()
	f := &fakeNew{phase: control.StandbySwitched, noted: control.StandbyImports{First: "b1", Last: "b1", LastIndex: 10}}
	at := uint64(time.Date(2026, 12, 26, 3, 10, 0, 0, time.UTC).UnixMilli())
	if _, err := runGuardAt(f, "b1", 10, at, false); err == nil || !strings.Contains(err.Error(), "exported 2026-12-26 03:10 UTC, 4 days ago") {
		t.Fatalf("%v", err)
	}
	if _, err := runGuardAt(f, "b1", 10, 0, false); err == nil || !strings.Contains(err.Error(), "exported at an unknown time") {
		t.Fatalf("%v", err)
	}
}
