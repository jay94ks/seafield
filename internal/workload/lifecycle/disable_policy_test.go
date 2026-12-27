// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"errors"
	"fmt"
	"testing"
)

// A full policy history gives up its oldest unused version; when every
// version is in use, disabling says so.
func TestDisablePolicyInAFullHistory(t *testing.T) {
	book, err := NewCatalog([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	book.d.Revision = 1
	fact := signedSource(1, "package checker\n")
	if err := book.rememberPublication(fact); err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 128; i++ {
		p := sourcePolicy()
		p.Revision = i
		book.d.Policies["tenant"] = append(book.d.Policies["tenant"], p)
		use := Use{Tenant: "tenant", ID: fmt.Sprintf("use%d", i), Kind: "app-binding", Principal: "alice", Node: "node", Owner: [32]byte{2}, Parent: [32]byte{3}, PolicyRevision: i, Sources: []SourceFact{fact}}
		book.d.Uses[catalogKey(use.Tenant, use.ID)] = use
	}
	if _, _, err := book.DisablePolicy("tenant"); !errors.Is(err, ErrPolicyHistoryFull) {
		t.Fatal(err)
	}
	delete(book.d.Uses, catalogKey("tenant", "use1"))
	next, found, err := book.DisablePolicy("tenant")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	got, _ := next.Policy("tenant", 0)
	if !samePolicy(got, blankPolicy("tenant", 129)) {
		t.Fatal("the earlier settings stayed", got)
	}
	if _, found, err := next.DisablePolicy("tenant"); found || err != nil {
		t.Fatal(found, err)
	}
}
