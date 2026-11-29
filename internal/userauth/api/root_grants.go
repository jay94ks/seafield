// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// RootGrantsMethod reads which tenants may run root-mode containers on
// which server: every grant for a system administrator, else only the
// session's own tenants. Changes are the management change set-root-grant.
var RootGrantsMethod = Method[control.RootGrantQuery, control.RootGrantView]{Name: "root-grants"}
