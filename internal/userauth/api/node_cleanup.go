// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// NodeCleanupPlanQuery names a removed server whose left-behind records a
// cleanup would let go.
type NodeCleanupPlanQuery struct{ Node string }

func (q NodeCleanupPlanQuery) Valid() bool { return lifecycle.ValidID(q.Node) }

// NodeCleanupPlanMethod plans `sfcli node cleanup NODE` (system
// administrator). It changes nothing.
var NodeCleanupPlanMethod = Method[NodeCleanupPlanQuery, control.NodeCleanupPlan]{Name: "node-cleanup-plan"}
