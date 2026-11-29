// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// RegistryMaintenancePlanQuery asks for the change one maintenance action
// (other than prune) would submit.
type RegistryMaintenancePlanQuery struct {
	Tenant string
	Query  control.RegistryMaintenanceQuery
}

func (q RegistryMaintenancePlanQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid(true) && q.Query.Action != control.RegistryPruneAction
}

// RegistryMaintenanceStatusQuery reads one maintenance operation.
type RegistryMaintenanceStatusQuery struct{ Tenant, Operation string }

func (q RegistryMaintenanceStatusQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && (control.RegistryMaintenanceQuery{Operation: q.Operation}).Valid(false)
}

var RegistryMaintenancePlanMethod = Method[RegistryMaintenancePlanQuery, control.RegistryMaintenancePlan]{Name: "registry-maintenance-plan"}

var RegistryMaintenanceStatusMethod = Method[RegistryMaintenanceStatusQuery, control.RegistryMaintenanceStatus]{Name: "registry-maintenance-status"}
