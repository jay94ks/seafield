// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"
)

// Reading the book row by row accepts exactly the books the whole-book
// canonical check accepts, including books changed inside one row.
func TestAppsBookByRowMatchesWholeCanonical(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	raw, _, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	var parts appCheckpointRows
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts.Apps) == 0 {
		t.Fatal("fixture has no app rows", err)
	}
	row := parts.Apps[0]
	at := bytes.Index(raw, row)
	if at < 0 {
		t.Fatal("row not found")
	}
	inRow := func(change func([]byte) []byte) []byte {
		out := append([]byte{}, raw[:at]...)
		out = append(out, change(bytes.Clone(row))...)
		return append(out, raw[at+len(row):]...)
	}
	cases := map[string][]byte{
		"same":          raw,
		"space in row":  inRow(func(r []byte) []byte { return append([]byte{' '}, r...) }),
		"unknown field": inRow(func(r []byte) []byte { return append([]byte(`{"Unknown":1,`), r[1:]...) }),
		"duplicate":     inRow(func(r []byte) []byte { return append([]byte(`{"LastVersion":7,`), r[1:]...) }),
		"null row":      inRow(func([]byte) []byte { return []byte("null") }),
		"escaped":       inRow(func(r []byte) []byte { return bytes.Replace(r, []byte(`"Origin"`), []byte(`"Origin"`), 1) }),
		"trailing":      append(bytes.Clone(raw), ' '),
		"header space":  append([]byte{' '}, raw...),
	}
	for name, book := range cases {
		forgetAppRowMemos()
		var whole appCheckpoint
		wholeOK := canonical(book, &whole) == nil
		for range 2 { // the second read comes from the row memo
			disk, _, ok := decodeAppsBookByRow(book)
			if ok != wholeOK {
				t.Fatalf("%s: by row %v, whole %v", name, ok, wholeOK)
			}
			if ok {
				a, _ := json.Marshal(disk)
				b, _ := json.Marshal(whole)
				if !bytes.Equal(a, b) {
					t.Fatalf("%s: different decode", name)
				}
			}
		}
	}
}

// A second decode of the same book takes its rows from the memo and gives
// the same Apps; a full decode agrees.
func TestAppsRowMemoAgreesWithFullDecode(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	raw, revision, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	forgetAppRowMemos()
	first, err := f.p.decodeAppsWith(f.s, raw, revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(appRowsChecked.m) == 0 {
		t.Fatal("no checked row kept")
	}
	second, err := f.p.decodeAppsWith(f.s, raw, revision, true)
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.p.decodeAppsWith(f.s, raw, revision, false)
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
	if sum := sha256.Sum256(raw); appRowMemoKey(other.policyKey(), sum) == appRowMemoKey(f.p.policyKey(), sum) {
		t.Fatal("policy not in the row key")
	}
}

// A deploy writes the app's row again at every step. The memos keep the rows
// of the last two books, not one decoded row per step.
func TestAppsRowMemosDropRowsOfOlderBooks(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	raw, revision, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	forgetAppRowMemos()
	var book appCheckpoint
	if canonical(raw, &book) != nil || len(book.Apps) == 0 || len(book.Apps[0].Versions) == 0 {
		t.Fatal("fixture has no app version")
	}
	step := func(i int) []byte {
		next := book
		next.Apps = append([]appRow{}, book.Apps...)
		row := &next.Apps[0]
		row.Versions = append([]appVersion{}, row.Versions...)
		row.Versions[0].CompletedAt = row.Versions[0].AcceptedAt + uint64(i) + 1
		out, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	limit := 2 * len(book.Apps)
	for i := range 40 {
		// An apply reads the book before and after its command.
		for _, at := range []int{i, i + 1, i} {
			if _, err := f.p.decodeAppsWith(f.s, step(at), revision, true); err != nil {
				t.Fatal(i, err)
			}
		}
		if d, c := len(appRowsDecoded.m), len(appRowsChecked.m); d > limit || c > limit {
			t.Fatalf("after %d steps the memos hold %d decoded and %d checked rows, want at most %d", i+1, d, c, limit)
		}
	}
	// The rows of both books of the last apply are still there.
	for _, at := range []int{39, 40} {
		var parts appCheckpointRows
		if err := json.Unmarshal(step(at), &parts); err != nil {
			t.Fatal(err)
		}
		if _, ok := appRowsChecked.get(appRowMemoKey(f.p.policyKey(), sha256.Sum256(parts.Apps[0]))); !ok {
			t.Fatalf("the row of step %d was dropped", at)
		}
	}
}

func forgetAppRowMemos() {
	appRowsDecoded.forget()
	appRowsChecked.forget()
}
