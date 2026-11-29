// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// OwnedVPSReply is the owned VPS screen and the root revision that
// attach/detach/set-owned-vps pin. The accounts are written through the
// provider accounts (ProviderAccountsMethod).
type OwnedVPSReply struct {
	Page         control.OwnedVPSPage
	RootRevision uint64
	// Status is the leader's vendor readings (asked with Status).
	Status *control.OwnedVPSStatus `json:",omitempty"`
	// Instances is the asked account's VMs (asked with Instances).
	Instances *[]control.OwnedVPSInstance `json:",omitempty"`
}

// OwnedVPSMethod reads the owned VPS servers and the Owned-vendor accounts
// (system administrators). It is apart from VPSMethod, which shows only
// managed accounts and servers (Jay 2026-11-28 14:04 KST).
var OwnedVPSMethod = Method[control.OwnedVPSQuery, OwnedVPSReply]{Name: "owned-vps"}
