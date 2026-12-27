// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// TransitPermitsMethod reads the transit permit book.
var TransitPermitsMethod = Method[control.TransitPermitQuery, control.TransitPermitPage]{Name: "transit-permits"}
