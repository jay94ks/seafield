// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// NodeDrainStatusQuery selects a drain's status; Operation may be empty for
// the node's latest original drain.
type NodeDrainStatusQuery control.NodeDrainQuery

func (q NodeDrainStatusQuery) Valid() bool { return control.NodeDrainQuery(q).ValidStatus() }

var NodeDrainPlanMethod = Method[control.NodeDrainQuery, control.NodeDrainPlan]{Name: "node-drain-plan"}

var NodeDrainStatusMethod = Method[NodeDrainStatusQuery, control.NodeDrainStatus]{Name: "node-drain-status"}
