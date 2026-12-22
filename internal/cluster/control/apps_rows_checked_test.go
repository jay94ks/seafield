// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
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
	if len(appRowsChecked.m) == 0 {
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
