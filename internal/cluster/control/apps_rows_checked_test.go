// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A row changed in storage is accepted by the row memo exactly when the full
// checks accept it, including rows changed inside one object.
func TestAppsRowMemoMatchesFullChecksOnChangedRows(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	rd, revision, err := f.p.readAppsRoot(f.s)
	if err != nil || len(rd.root.Keys) == 0 {
		t.Fatal("fixture has no app rows", err)
	}
	key := rd.root.Keys[0]
	row, err := f.p.readAppRow(f.s, key, revision)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"same":          row,
		"space in row":  append([]byte{' '}, row...),
		"unknown field": append([]byte(`{"Unknown":1,`), row[1:]...),
		"duplicate":     append([]byte(`{"LastVersion":7,`), row[1:]...),
		"null row":      []byte("null"),
		"trailing":      append(bytes.Clone(row), ' '),
	}
	for name, changed := range cases {
		forgetAppRowMemos()
		writes, code := writeCheckpoint(f.s, appRowKey(key), f.p.Cluster, f.p.TrustRoot, revision, changed)
		if code != state.Applied {
			continue // not a storable row at all
		}
		writes[AppsKey] = []byte(f.s.Object(AppsKey).Value) // a module step writes its root
		bad := permitDecodeWrites(t, f.s, AppsKey, writes)
		badRoot, badRevision, err := f.p.readAppsRoot(bad)
		if err != nil {
			t.Fatal(name, err)
		}
		var results [2]error
		var apps [2]Apps
		for i, memo := range []bool{true, false} {
			for range 2 { // the second read comes from the row memo
				apps[i], results[i] = f.p.decodeAppsWith(bad, badRoot, badRevision, memo, nil)
			}
		}
		if fmt.Sprint(results[0]) != fmt.Sprint(results[1]) {
			t.Fatalf("%s: by row %v, whole %v", name, results[0], results[1])
		}
		if results[0] == nil {
			if why := sameApps(apps[0], apps[1]); why != "" {
				t.Fatalf("%s: %s", name, why)
			}
		}
	}
}

// A second decode of the same book takes its rows from the memo and gives
// the same Apps; a full decode agrees.
func TestAppsRowMemoAgreesWithFullDecode(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	rd, revision, err := f.p.readAppsRoot(f.s)
	if err != nil {
		t.Fatal(err)
	}
	raw := rd.raw
	forgetAppRowMemos()
	first, err := f.p.decodeAppsWith(f.s, rd, revision, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if appRowsChecked.count() == 0 {
		t.Fatal("no checked row kept")
	}
	second, err := f.p.decodeAppsWith(f.s, rd, revision, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.p.decodeAppsWith(f.s, rd, revision, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if why := sameApps(first, full); why != "" {
		t.Fatal(why)
	}
	if why := sameApps(second, full); why != "" {
		t.Fatal(why)
	}
	// A different Policy never reuses the rows.
	other := f.p
	other.Issuers = append(other.Issuers, [32]byte{9})
	if appRowMemoKey(other.policyKey(), raw) == appRowMemoKey(f.p.policyKey(), raw) {
		t.Fatal("policy not in the row key")
	}
}

func forgetAppRowMemos() {
	appRowsDecoded.forget()
	appRowsChecked.forget()
}

// A deploy writes a new form of the same app row for every command it applies.
// The memos keep at most formsPerApp forms of each live app however many steps
// there are, a cold reader
// of the current book still agrees with a full decode, and an app that left the
// book drops its forms.
func TestAppsRowMemosKeepTwoFormsPerLiveApp(t *testing.T) {
	f, o, _ := observedTaskFixture(t, "docker")
	forgetAppRowMemos()
	inventoryMemo.forget()
	apps := func() int {
		a, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return a.count()
	}
	live := apps()
	for step := 0; step < 12; step++ {
		o.Sequence++
		o.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(o))
		managedDNSTaskCoreProgress(t, f, "source-app", "observe", o.Key, &o)
		if got := apps(); got != live {
			t.Fatal("the number of apps changed", got, live)
		}
		for name, n := range map[string]int{"decoded rows": appRowsDecoded.count(), "checked rows": appRowsChecked.count(), "inventories": inventoryMemo.count()} {
			if n > formsPerApp*live {
				t.Fatalf("step %d: %s hold %d forms for %d live app(s), more than %d each", step, name, n, live, formsPerApp)
			}
		}
	}
	// A cold reader of the current book (nothing reused from a previous decode)
	// agrees with a full decode and takes the current row from the memo.
	rd, revision, err := f.p.readAppsRoot(f.s)
	if err != nil {
		t.Fatal(err)
	}
	before := appRowsChecked.count()
	cold, err := f.p.decodeAppsWith(f.s, rd, revision, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.p.decodeAppsWith(f.s, rd, revision, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if why := sameApps(cold, full); why != "" {
		t.Fatal(why)
	}
	if appRowsChecked.count() != before {
		t.Fatal("a cold reader of the current book did not find its row in the memo")
	}
	// An app that left the book drops its forms.
	retainAppForms(nil)
	if appRowsDecoded.count()+appRowsChecked.count()+inventoryMemo.count() != 0 {
		t.Fatal("forms of an app that is no longer in the book were kept")
	}
	for key := range storedRefsRead.entries {
		if strings.HasPrefix(key, appRowPrefix) {
			t.Fatal("the stored refs of an app row that left the book were kept: " + key)
		}
	}
}

// The memo itself: newest first, two per app, the same bytes are not stored
// twice, and retain keeps only the live apps.
func TestFormMemoKeepsTheNewestTwoPerApp(t *testing.T) {
	var m formMemo[int]
	for i := 1; i <= 5; i++ {
		m.put("a", [32]byte{byte(i)}, i)
	}
	m.put("b", [32]byte{9}, 9)
	m.put("b", [32]byte{9}, 9)
	if m.count() != 3 {
		t.Fatal("forms held", m.count())
	}
	if _, ok := m.get("a", [32]byte{3}); ok {
		t.Fatal("an old form was kept")
	}
	if v, ok := m.get("a", [32]byte{5}); !ok || v != 5 {
		t.Fatal("the newest form was lost")
	}
	if v, ok := m.get("a", [32]byte{4}); !ok || v != 4 {
		t.Fatal("the previous form was lost")
	}
	m.retain([]string{"b"})
	if _, ok := m.get("a", [32]byte{5}); ok || m.count() != 1 {
		t.Fatal("a dead app's forms were kept")
	}
}

// An app row that left the book is never read again, so its remembered stored
// refs would stay for ever. Creating and deleting apps under many names leaves
// one entry per stored row, not one per name ever used.
func TestStoredRefsMemoFollowsTheStoredRows(t *testing.T) {
	var m refsMemo
	refs := map[string]bool{"a": true}
	m.put(state.ObjectsMark{}, AppsKey, refs)
	m.put(state.ObjectsMark{}, "control/vault", refs)
	var live []string
	for i := 0; i < 500; i++ {
		name := appKey("hsim", fmt.Sprint("app-", i))
		m.put(state.ObjectsMark{}, appRowKey(name), refs)
		if i%50 == 0 {
			live = append(live, name)
		}
		if i%100 == 99 {
			m.retainRows(live)
		}
	}
	m.retainRows(live)
	if got, want := m.count(), len(live)+2; got != want {
		t.Fatalf("%d entries for %d stored rows and 2 other books", got, len(live))
	}
	m.retainRows(nil)
	if got := m.count(); got != 2 {
		t.Fatalf("%d entries left after every app was deleted, want the 2 other books", got)
	}
}
