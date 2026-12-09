// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// VPSReply is the reply of the vps method. Offer is set only when the query
// asked for one.
type VPSReply struct {
	Page         control.VPSPage
	RootRevision uint64
	Offer        *control.VPSOffer     `json:",omitempty"`
	Status       *control.VPSStatus    `json:",omitempty"`
	Logs         *control.VPSLogs      `json:",omitempty"`
	Login        *control.VPSLogin     `json:",omitempty"`
	RetryJoin    *control.VPSRetryJoin `json:",omitempty"`
}

var VPSMethod = Method[control.VPSQuery, VPSReply]{Name: "vps"}
