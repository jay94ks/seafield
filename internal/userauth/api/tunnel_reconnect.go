// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// TunnelPlanQuery names one down server-to-server link to reconnect.
type TunnelPlanQuery struct{ Node, Peer string }

func (q TunnelPlanQuery) Valid() bool {
	return control.TunnelQuery{Node: q.Node, Peer: q.Peer}.Valid(true)
}

// TunnelStatusQuery names one recorded reconnect operation.
type TunnelStatusQuery struct{ Operation string }

func (q TunnelStatusQuery) Valid() bool {
	return control.TunnelQuery{Operation: q.Operation}.Valid(false)
}

// TunnelReconnectPlanMethod plans the reconnect of a link the servers'
// signed observations report down (system administrator).
var TunnelReconnectPlanMethod = Method[TunnelPlanQuery, control.TunnelPlan]{Name: "tunnel-reconnect-plan"}

// TunnelReconnectStatusMethod reads one reconnect operation.
var TunnelReconnectStatusMethod = Method[TunnelStatusQuery, control.TunnelStatus]{Name: "tunnel-reconnect-status"}
