// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// IngressesMethod reads ingress mappings, blocks, node summaries and a
// server's gateways. The observer asks each owner server; the reply is kept
// only when the leader's current page still selects the same rows.
var IngressesMethod = Method[control.IngressQuery, control.IngressPage]{Name: "ingresses"}
