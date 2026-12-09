// SPDX-License-Identifier: Apache-2.0

package network

import (
	"os"
	"slices"
	"testing"

	"github.com/google/nftables"
	"github.com/jay94ks/seafield/internal/engine"
)

// A re-initialized cluster gives this server a new owner; the earlier
// owner's isolation table is removed, this owner's, a retained (earlier node
// key) owner's and other tables stay.
// Guarded like the other native nft tests: an owned network namespace only.
func TestRealBoundaryRemoveForeignIsolationKeepsOwnAndOtherTables(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	owner, earlier, retained := engine.Owner([32]byte{1}, [32]byte{2}), engine.Owner([32]byte{3}, [32]byte{2}), engine.Owner([32]byte{1}, [32]byte{4})
	c := &nftables.Conn{}
	for _, name := range []string{isolationTable(owner), isolationTable(earlier), isolationTable(retained), "sfc_cluster_apps_test", "other"} {
		c.AddTable(&nftables.Table{Name: name, Family: nftables.TableFamilyINet})
	}
	if err = c.Flush(); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveForeignIsolation(owner, retained)
	if err != nil || !slices.Equal(removed, []string{isolationTable(earlier)}) {
		t.Fatal(removed, err)
	}
	tables, err := c.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range tables {
		names = append(names, table.Name)
	}
	slices.Sort(names)
	want := []string{"other", isolationTable(owner), isolationTable(retained), "sfc_cluster_apps_test"}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
	if removed, err = RemoveForeignIsolation(owner, retained); err != nil || removed != nil {
		t.Fatal("second pass", removed, err)
	}
}
