// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// CompactPlanQuery asks for one page of a manual Raft compaction preview.
type CompactPlanQuery struct {
	Selection control.CompactSelection
	After     string `json:",omitempty"`
}

func (q CompactPlanQuery) Valid() bool { return q.CompactQuery().Valid(true) }

func (q CompactPlanQuery) CompactQuery() control.CompactQuery {
	return control.CompactQuery{Selection: &q.Selection, After: q.After}
}

// CompactStatusQuery asks for one page of an original compaction job.
type CompactStatusQuery struct {
	Operation string
	After     string `json:",omitempty"`
}

func (q CompactStatusQuery) Valid() bool { return q.CompactQuery().Valid(false) }

func (q CompactStatusQuery) CompactQuery() control.CompactQuery {
	return control.CompactQuery{Operation: q.Operation, After: q.After}
}

var CompactPlanMethod = Method[CompactPlanQuery, control.CompactPlanPage]{Name: "raft-compact-plan"}

var CompactStatusMethod = Method[CompactStatusQuery, control.CompactStatusPage]{Name: "raft-compact-status"}
