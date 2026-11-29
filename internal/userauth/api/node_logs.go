// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

var NodeLogsMethod = Method[control.NodeLogsQuery, control.NodeLogsPage]{Name: "node-logs"}
