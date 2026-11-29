// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// R09 bundle 5c: task-restart-plan and task-restart-status
// (devel/refactor/09-request-reply-union.md).

// TaskRestartPlanQuery plans one task restart or standalone control.
type TaskRestartPlanQuery struct {
	Tenant string
	control.TaskRestartQuery
}

func (q TaskRestartPlanQuery) Valid() bool { return q.Tenant != "" && q.TaskRestartQuery.Valid(true) }

// TaskRestartStatusQuery reads one accepted restart or control operation.
type TaskRestartStatusQuery struct {
	Tenant string
	control.TaskRestartQuery
}

func (q TaskRestartStatusQuery) Valid() bool {
	return q.Tenant != "" && q.TaskRestartQuery.Valid(false)
}

// TaskRestartPlanReply is the plan and the module epoch a change built from
// it uses.
type TaskRestartPlanReply struct {
	Plan        control.TaskRestartPlan
	ModuleEpoch uint64
}

// TaskRestartPlanMethod needs Read in the tenant; the plan itself checks
// the action's own permission.
var TaskRestartPlanMethod = Method[TaskRestartPlanQuery, TaskRestartPlanReply]{Name: "task-restart-plan"}

// TaskRestartStatusMethod needs Read in the tenant.
var TaskRestartStatusMethod = Method[TaskRestartStatusQuery, control.TaskRestartStatus]{Name: "task-restart-status"}
