// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// LifecyclesQuery selects one page of a tenant's lifecycle book: its policy
// and every script version.
type LifecyclesQuery struct {
	Tenant string
	After  string `json:",omitempty"`
}

func (q LifecyclesQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && len(q.After) <= 512 }

// LifecyclesPage is one lifecycle entry and the cursor of the next.
// Revision is the book's own revision and RootRevision the committed
// object's; a reader joining pages requires both to stay the same.
type LifecyclesPage struct {
	Items        []control.LifecycleEntry
	Next         string `json:",omitempty"`
	Revision     uint64
	RootRevision uint64
}

// LifecyclesMethod needs ManageServices in the tenant (checked by
// control.Policy.LifecyclePage).
var LifecyclesMethod = Method[LifecyclesQuery, LifecyclesPage]{Name: "lifecycles"}
