// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/deployment"
)

// CDProbeQuery asks the selected server to read a Git source once with its
// own installed profiles; the reply's Data is the deployment.GitProbeResult.
type CDProbeQuery struct {
	Tenant string
	Probe  deployment.GitProbeRequest
}

func (q CDProbeQuery) Valid() bool { return q.Tenant != "" && q.Probe.Valid() }

// CDProbeMethod is answered on the server the client selected, never on the
// leader and never through a relay: the credentials it reads are local to
// that provider.
var CDProbeMethod = Method[CDProbeQuery, deployment.GitProbeResult]{Name: "cd-probe"}
