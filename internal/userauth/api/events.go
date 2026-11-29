// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/eventlog"
)

// EventsMethod reads one page of the event log. A tenant's events need
// Read in it; the cluster-wide log (no tenant) needs ManageCluster.
var EventsMethod = Method[eventlog.Query, eventlog.Page]{Name: "events"}
