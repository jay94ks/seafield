// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

var NodeRemovePlanMethod = Method[NodeQuery, control.NodeRemovePlan]{Name: "node-remove-plan"}

var NodeDemotePlanMethod = Method[NodeQuery, control.NodeVotingPlan]{Name: "node-demote-plan"}
