// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// UserDeletePlanMethod is a system administrator's plan for deleting an
// account: why it would be refused now and what it leaves behind. The
// delete itself is the management change delete-user.
var UserDeletePlanMethod = Method[control.UserDeletePlanQuery, control.UserDeletePlan]{Name: "user-delete-plan"}
