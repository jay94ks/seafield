// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// RegistryActionQuery asks for the change starting, stopping or deleting one
// registry would submit.
type RegistryActionQuery struct {
	Tenant string
	Query  control.RegistryActionQuery
}

func (q RegistryActionQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && q.Query.Valid() }

// RegistryActionPlanMethod: the policy planner authorizes the action.
var RegistryActionPlanMethod = Method[RegistryActionQuery, control.RegistryActionPlan]{Name: "registry-action-plan"}
