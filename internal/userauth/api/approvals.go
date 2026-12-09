// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ApprovalsQuery reads approval items (devel/design/approvals.md §6). With
// no Tenant it reads the cluster-level items (every tenant's route host
// requests, for system administrators; nobody else gets any). With Tenant
// it reads that tenant's items. States default to pending; Mine keeps the
// items the reader can decide. After is the last Key of the previous page.
type ApprovalsQuery struct {
	Tenant string   `json:",omitempty"`
	Kinds  []string `json:",omitempty"`
	States []string `json:",omitempty"`
	Mine   bool     `json:",omitempty"`
	After  string   `json:",omitempty"`
}

func (q ApprovalsQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && len(q.After) <= 512 && q.Filter().Valid()
}

func (q ApprovalsQuery) Filter() control.ApprovalFilter {
	return control.ApprovalFilter{Kinds: q.Kinds, States: q.States, Mine: q.Mine}
}

// ApprovalsPage is one page sorted by Key. Next is "" on the last page.
// Revision is the newest revision of the records the items come from
// (certificates, resources, apps, vault, catalog); a reader re-reads when
// it changes. Each item carries its own Revision for its decision.
type ApprovalsPage struct {
	Items    []control.Approval `json:",omitempty"`
	Next     string             `json:",omitempty"`
	Revision uint64
}

// ApprovalsPageSize is the most items in one page.
const ApprovalsPageSize = 64

var ApprovalsMethod = Method[ApprovalsQuery, ApprovalsPage]{Name: "approvals"}
