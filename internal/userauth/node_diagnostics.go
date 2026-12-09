// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"
)

// NodeDiagnostics reads a server's diagnostics bundle; cpuProfile > 0 also
// records a CPU profile of that length (whole seconds) on the server.
func (c Client) NodeDiagnostics(ctx context.Context, peer sfcp.Peer, session access.Session, node string, cpuProfile time.Duration) (control.NodeDiagnosticsBundle, error) {
	seconds := (cpuProfile + time.Second - 1) / time.Second
	if !lifecycle.ValidID(node) || cpuProfile < 0 || seconds > control.NodeDiagnosticsMaxCPUProfileSeconds {
		return control.NodeDiagnosticsBundle{}, access.ErrInvalid
	}
	bundle, err := call(ctx, c, peer, session, api.NodeDiagnosticsMethod, api.NodeDiagnosticsQuery{Node: node, CPUProfileSeconds: uint8(seconds)})
	if err != nil {
		return control.NodeDiagnosticsBundle{}, err
	}
	if !bundle.Valid(node) {
		return control.NodeDiagnosticsBundle{}, sfcp.ErrAdmission
	}
	return bundle, nil
}

var _ = define(api.NodeDiagnosticsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.NodeDiagnosticsQuery) (control.NodeDiagnosticsBundle, string) {
	// A diagnostics-read grant for this node, not cluster management
	// (devel/design/diagnostics.md "읽기 권한").
	read, err := s.Policy.ReadNodeDiagnostics(view.State, session, time.Now().Unix(), q.Node, control.NodeReadDiagnostics)
	if err != nil {
		diagnosticsRefusal(ctx, s, view, session, q.Node)
		return control.NodeDiagnosticsBundle{}, "denied"
	}
	read.CPUProfileSeconds = q.CPUProfileSeconds
	if s.NodeDiagnostics == nil {
		return control.NodeDiagnosticsBundle{}, "unavailable"
	}
	result, err := s.NodeDiagnostics(ctx, read)
	if err != nil || !result.Valid(q.Node) {
		return control.NodeDiagnosticsBundle{}, "unavailable"
	}
	return result, "ok"
})
