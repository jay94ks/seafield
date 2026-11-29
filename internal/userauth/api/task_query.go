// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// TaskQuery selects one page of tasks.
type TaskQuery struct {
	control.TaskSelection
	After string `json:",omitempty"`
}

func (q TaskQuery) Valid() bool { return q.TaskSelection.Valid() && len(q.After) <= 512 }

// TasksMethod pages accepted tasks and their signed observations; the policy
// reader authorizes Read on each tenant and server it shows.
var TasksMethod = Method[TaskQuery, control.TasksPage]{Name: "tasks"}
