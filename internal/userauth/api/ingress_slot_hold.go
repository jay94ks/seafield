// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// IngressSlotHoldMethod stops or resumes one ingress tree slot (or entry) on
// one node, or lists that node's holds, without Raft
// (devel/design/ingress-tree/operations.md).
var IngressSlotHoldMethod = Method[control.IngressSlotHold, control.IngressSlotHoldResult]{Name: "ingress-slot-hold"}
