// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// appsDecodeIdentity names one decode of the book: the same value means the
// same shared rows.
func appsDecodeIdentity(a Apps) uintptr { return reflect.ValueOf(a.entries).Pointer() }

// appsDigest is the book's exact checkpoint, which a reader must not change.
func appsDigest(t *testing.T, f *backupCoreFixture, s state.State, a Apps) [32]byte {
	t.Helper()
	cp, code := f.p.appsCheckpoint(s, a)
	if code != state.Applied {
		t.Fatal(code)
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(raw)
}

// Callers that read the book of two states at once (a pass that holds its
// state while later entries are applied) decode each book once, not again at
// every alternate call.
func TestAppsOfTwoStatesAreDecodedOnceEach(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	before := f.s
	managedDNSTaskCoreBegin(t, f, "second", "10.80.1.11", "second")
	after := f.s
	if before.Object(AppsKey).Revision == after.Object(AppsKey).Revision {
		t.Fatal("the fixture did not change the apps book")
	}
	resetPermitAppsDecodes()
	a1, err := f.p.ReadApps(before)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := f.p.ReadApps(after)
	if err != nil {
		t.Fatal(err)
	}
	if appsDecodeIdentity(a1) == appsDecodeIdentity(a2) {
		t.Fatal("two books share one decode")
	}
	for i := 0; i < 5; i++ {
		b1, err := f.p.ReadApps(before)
		if err != nil || appsDecodeIdentity(b1) != appsDecodeIdentity(a1) {
			t.Fatalf("the earlier state was decoded again (round %d, %v)", i, err)
		}
		b2, err := f.p.ReadApps(after)
		if err != nil || appsDecodeIdentity(b2) != appsDecodeIdentity(a2) {
			t.Fatalf("the later state was decoded again (round %d, %v)", i, err)
		}
	}
}

// Only a few decodes are kept: older ones are dropped, and decoding them again
// gives the same book.
func TestAppsDecodesKeptAreBounded(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	states := []state.State{f.s}
	for i, address := range []string{"10.80.1.11", "10.80.1.12", "10.80.1.13"} {
		name := []string{"second", "third", "fourth"}[i]
		managedDNSTaskCoreBegin(t, f, name, address, name)
		states = append(states, f.s)
	}
	resetPermitAppsDecodes()
	want := make([][32]byte, len(states))
	for i, s := range states {
		a, err := f.p.ReadApps(s)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = appsDigest(t, f, s, a)
	}
	permitAppsOlderMu.Lock()
	kept := len(permitAppsOlder)
	permitAppsOlderMu.Unlock()
	if kept != permitAppsOlderCount {
		t.Fatalf("%d older decodes kept, want %d", kept, permitAppsOlderCount)
	}
	for i, s := range states { // the dropped one is decoded again to the same book
		a, err := f.p.ReadApps(s)
		if err != nil || appsDigest(t, f, s, a) != want[i] {
			t.Fatalf("state %d read again differs: %v", i, err)
		}
	}
}

// Every reader of the shared decode leaves it as it was: the book's checkpoint
// is the same before and after each one.
func TestReadersLeaveTheSharedAppsUnchanged(t *testing.T) {
	f, owner, q := permitDecodeFixture(t)
	resetPermitAppsDecodes()
	shared, err := f.p.ReadApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	want := appsDigest(t, f, f.s, shared)
	readers := map[string]func() error{
		"ReadApps":         func() error { _, err := f.p.ReadApps(f.s); return err },
		"Apps":             func() error { _, err := f.p.Apps(f.s); return err },
		"AppBindingPermit": func() error { _, err := f.p.AppBindingPermit(f.s, owner, q); return err },
		"decode again": func() error {
			raw, revision, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot)
			if err != nil {
				return err
			}
			_, err = f.p.decodeApps(f.s, raw, revision)
			return err
		},
	}
	for name, read := range readers {
		if err := read(); err != nil {
			t.Fatal(name, err)
		}
		if got := appsDigest(t, f, f.s, shared); got != want {
			t.Fatalf("%s changed the shared decode", name)
		}
	}
}

// Two callers on two states of a book of many apps, as in a node: a pass on
// the state it started with and the FSM on the one after an entry. Twenty
// rounds cost about what one decode costs, not twenty.
func TestAlternateReadsOfTwoStatesAllocateLikeOneDecode(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	for i := 0; i < 12; i++ {
		name := "bench" + string(rune('a'+i))
		managedDNSTaskCoreBegin(t, f, name, fmt.Sprintf("10.80.1.%d", 20+i), name)
	}
	before := f.s
	managedDNSTaskCoreBegin(t, f, "benchz", "10.80.1.40", "benchz")
	after := f.s
	allocated := func(run func()) uint64 {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		run()
		runtime.ReadMemStats(&b)
		return b.TotalAlloc - a.TotalAlloc
	}
	resetPermitAppsDecodes()
	one := allocated(func() {
		if _, err := f.p.ReadApps(before); err != nil {
			t.Fatal(err)
		}
	})
	resetPermitAppsDecodes()
	const rounds = 20
	all := allocated(func() {
		for i := 0; i < rounds; i++ {
			if _, err := f.p.ReadApps(before); err != nil {
				t.Fatal(err)
			}
			if _, err := f.p.ReadApps(after); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Logf("one decode %d bytes; %d rounds of two reads %d bytes", one, rounds, all)
	if all > 4*one {
		t.Fatalf("%d rounds allocated %d bytes, one decode %d", rounds, all, one)
	}
}
