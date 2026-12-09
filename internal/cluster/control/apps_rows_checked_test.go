// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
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
	if appRowMemoKey(other.policyKey(), raw) == appRowMemoKey(f.p.policyKey(), raw) {
		t.Fatal("policy not in the row key")
	}
}

func forgetAppRowMemos() {
	appRowsDecoded.forget()
	appRowsChecked.forget()
}
