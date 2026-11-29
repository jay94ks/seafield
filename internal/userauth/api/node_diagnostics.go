// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// NodeQuery names the one server a per-node plan or bundle is about.
type NodeQuery struct{ Node string }

func (q NodeQuery) Valid() bool { return lifecycle.ValidID(q.Node) }

// NodeDiagnosticsQuery names the server and, optionally, how many seconds of
// CPU profile its owner records into the bundle.
type NodeDiagnosticsQuery struct {
	Node              string
	CPUProfileSeconds uint8 `json:",omitempty"`
}

func (q NodeDiagnosticsQuery) Valid() bool {
	return lifecycle.ValidID(q.Node) && q.CPUProfileSeconds <= control.NodeDiagnosticsMaxCPUProfileSeconds
}

var NodeDiagnosticsMethod = Method[NodeDiagnosticsQuery, control.NodeDiagnosticsBundle]{Name: "node-diagnostics"}
