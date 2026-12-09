// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectJournalsLeavesOutSpecs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Desired("net/a", Desired{Revision: 4, Resource: Resource{Generation: 2, Spec: "secret-spec", Present: true}}, 4); err != nil {
		t.Fatal(err)
	}
	var mine []JournalRow
	for _, r := range InspectJournals() {
		if r.Journal == path {
			mine = append(mine, r)
		}
	}
	if len(mine) != 1 || mine[0].Key != "net/a" || !mine[0].Desired.Present || mine[0].Desired.Generation != 2 || mine[0].DesiredRevision != 4 || mine[0].Applied.Present {
		t.Fatalf("rows = %+v", mine)
	}
	// S5 canary: the spec never reaches the diagnostics view.
	if raw, _ := json.Marshal(InspectJournals()); strings.Contains(string(raw), "secret-spec") {
		t.Fatal("a spec reached the journal view")
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	for _, r := range InspectJournals() {
		if r.Journal == path {
			t.Fatal("a closed journal is still listed")
		}
	}
}
