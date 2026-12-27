// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// IngressListMethod reads up to control.IngressListMax ingress mappings with
// their state, asking each owner server once (feature member-ingress-list-v1).
var IngressListMethod = Method[control.IngressListQuery, control.IngressList]{Name: "ingress-list"}
