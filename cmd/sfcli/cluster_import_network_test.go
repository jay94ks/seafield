// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
)

// A network and a domain of a bundle are re-registered end to end on a managed
// node, a second run adopts nothing, and an item the cluster refuses stops the
// import with the reason.
func TestImportAdoptsANetworkAndADomainEndToEnd(t *testing.T) {
	n := newCLINode(t, "lab")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	dir := filepath.Join(t.TempDir(), "bundle")
	net := `{"Tenant":"lab","Name":"lan","Members":[{"Node":"00000000000000a1","Pools":[{"ID":"pool","Prefix":"10.82.0.0/24","Gateway":"10.82.0.1","MTU":1280}]}]}`
	dom := `{"Op":"domain-add","Address":"example.org","Value":{"Owner":{"Kind":"tenant","Tenant":"lab"}}}`
	// The bundle carries the node, which the old cluster knew by an id that is
	// not the one of this cluster: a network names it by that old id.
	node := `{"Name":"node","OldNodeID":"00000000000000a1","OldOwners":["` + strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64) + `"]}`
	b := exportbundle.Bundle{ID: "b1", Items: []exportbundle.Item{
		{Kind: "nodes", OldID: "node", OldRevision: 1, Data: []byte(node)},
		{Kind: "networks", OldID: "lab/lan", OldRevision: 4, Data: []byte(net)},
		{Kind: "domains", OldID: "example.org", OldRevision: 2, Data: []byte(dom)},
	}}
	if err := exportbundle.Write(dir, b); err != nil {
		t.Fatal(err)
	}
	plan := n.run(0, "cluster", "import", "--dry-run", dir)
	if !strings.Contains(plan, "adopt  networks/lab/lan") || !strings.Contains(plan, "adopt  domains/example.org") {
		t.Fatal(plan)
	}
	done := n.run(0, "-y", "cluster", "import", dir)
	if !strings.Contains(done, "lab/lan") || !strings.Contains(done, "example.org") {
		t.Fatal(done)
	}
	again := n.run(0, "cluster", "import", "--dry-run", dir)
	if !strings.Contains(again, "skip   networks/lab/lan") || !strings.Contains(again, "skip   domains/example.org") || !strings.Contains(again, "0 item(s) would be adopted") {
		t.Fatal("a second run adopts nothing:", again)
	}
	// A network over a node that has not joined is refused with the node.
	bad := filepath.Join(t.TempDir(), "bad")
	away := `{"Tenant":"lab","Name":"far","Members":[{"Node":"elsewhere","Pools":[{"ID":"pool","Prefix":"10.83.0.0/24","Gateway":"10.83.0.1","MTU":1280}]}]}`
	if err := exportbundle.Write(bad, exportbundle.Bundle{ID: "b1", Items: append(slices.Clone(b.Items), exportbundle.Item{Kind: "networks", OldID: "lab/far", OldRevision: 1, Data: []byte(away)})}); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-y", "cluster", "import", bad}, &out, &diag); code == 0 {
		t.Fatal("a network on a node that has not joined was adopted:", out.String())
	}
	got := out.String() + diag.String()
	if !strings.Contains(got, "elsewhere") {
		t.Fatal("the refusal names the node:", got)
	}
}
