// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// IngressHealthMethod lists, or checks at once, the backends one node's
// ingress holds down; answered by the named node (relayed there).
var IngressHealthMethod = Method[control.IngressHealth, control.IngressHealthResult]{Name: "ingress-health"}
