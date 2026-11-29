// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// DiagnosticsReadMethod reads who may read which server's diagnostic
// records. A system administrator only. Changes are the management change
// set-diagnostics-read.
var DiagnosticsReadMethod = Method[control.DiagnosticsReadQuery, control.DiagnosticsReadView]{Name: "diagnostics-read"}
