// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// IngressHealthListMethod reads the down backends of every node the session
// may see, each asked once (feature member-health-list-v1).
var IngressHealthListMethod = Method[control.IngressHealthListQuery, control.IngressHealthList]{Name: "ingress-health-list"}

// NodeDrainsMethod reads every server's in-progress or newest drain.
var NodeDrainsMethod = Method[NoParams, control.NodeDrains]{Name: "node-drains"}
