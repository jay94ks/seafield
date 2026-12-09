// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A full cleanup book lets its oldest settled records go so the next node
// removal can still record its cleanup (근본 수정 6); revisions stay
// Dropped+i+1.
func TestNodeCleanupBookLetsSettledRecordsGo(t *testing.T) {
	f := newNodeStorageFixture(t)
	var book NodeCleanupBook
	for i := 0; i <= maxNodeCleanups; i++ {
		book.Records = append(book.Records, NodeCleanup{Node: fmt.Sprintf("n%d", i), Abandoned: []AbandonedSource{{Kind: "network-member", Key: fmt.Sprintf("network/x/%d", i), Generation: 1, Revision: 1}}})
	}
	book.Revision = uint64(len(book.Records))
	next, raw, ok := f.p.fitNodeCleanups(f.s, book)
	if !ok || raw == nil {
		t.Fatal("a book of settled records refused the next cleanup")
	}
	if len(next.Records) != maxNodeCleanups || next.Dropped != 1 || next.Records[0].Node != "n1" {
		t.Fatalf("kept %d records, dropped %d, first %s", len(next.Records), next.Dropped, next.Records[0].Node)
	}
	if next.Revision != next.Dropped+uint64(len(next.Records)) {
		t.Fatal("revision no longer Dropped+len")
	}
}

// A record whose registry run is still active is not settled: the book
// stays full rather than lose the answer abandonedBy gives for it.
func TestNodeCleanupBookKeepsRecordsStillAskedAbout(t *testing.T) {
	f, _ := imageBuildFixture(t)
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: "private", Action: "reserve", SpecRevision: 1, Generation: 1}, state.Applied)
	registries, err := f.p.Registries(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := registries.Entry("tenant", "private")
	if !ok || entry.Active == nil {
		t.Fatal("fixture registry has no active run")
	}
	held := NodeCleanup{Node: "n0", Abandoned: []AbandonedSource{{Kind: "registry-run", Key: "registry/" + entry.Spec.Key(), Generation: entry.Active.Generation, Revision: entry.Active.Generation}}}
	if f.p.nodeCleanupSettled(f.s, held) {
		t.Fatal("an active registry run counted as settled")
	}
	gone := held
	gone.Abandoned = []AbandonedSource{{Kind: "registry-run", Key: "registry/" + entry.Spec.Key(), Generation: entry.Active.Generation + 1, Revision: entry.Active.Generation + 1}}
	if !f.p.nodeCleanupSettled(f.s, gone) {
		t.Fatal("a registry run of another generation counted as held")
	}
	book := NodeCleanupBook{Records: []NodeCleanup{held}}
	for len(book.Records) <= maxNodeCleanups {
		book.Records = append(book.Records, NodeCleanup{Node: "n", Abandoned: []AbandonedSource{{Kind: "tun", Key: "k", Generation: 1, Revision: 1}}})
	}
	book.Revision = uint64(len(book.Records))
	if _, _, ok := f.p.fitNodeCleanups(f.s, book); ok {
		t.Fatal("the oldest record still asked about was let go")
	}
}
