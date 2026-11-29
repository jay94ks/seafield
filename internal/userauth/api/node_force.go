// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

var NodeForceRemovePlanMethod = Method[control.NodeForceQuery, control.NodeForcePlan]{Name: "node-force-remove-plan"}
