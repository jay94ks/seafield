// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// AddVPNKeyAction registers a VPN access key (access.AddVPNKey): Payload
// access.VPNKeyChange, Expected the account revision. The account itself or
// a system administrator; the key is the public half of a pair the user made
// on their own device, so there is no secret anywhere in the change.
const AddVPNKeyAction = "add-vpn-key"

// DeleteVPNKeyAction revokes a VPN access key (access.DeleteVPNKey): Payload
// access.VPNKeyDelete, Expected the account revision.
const DeleteVPNKeyAction = "delete-vpn-key"

// authorizeVPNKey is authorizeChange for the two VPN key actions: the account
// manages its own keys with its credential-management rights, anyone else
// needs the cluster's.
func (p Policy) authorizeVPNKey(c access.Catalog, op UserOperation) error {
	issuer := p.Issuer(op.Session.Issuer)
	var user string
	switch op.Change.Action {
	case AddVPNKeyAction:
		var v access.VPNKeyChange
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		user = v.User
	case DeleteVPNKeyAction:
		var v access.VPNKeyDelete
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		user = v.User
	default:
		return access.ErrInvalid
	}
	if user == op.Session.User {
		return c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, user)
	}
	return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, "", access.ManageCluster, "")
}

// vpnKeyRefused: a VPN key entry that does not name member vpn-keys. The
// feature is not announced yet, so no cluster takes one.
func vpnKeyRefused(action string, cmd state.Command) bool {
	return (action == AddVPNKeyAction || action == DeleteVPNKeyAction) && !cmd.Uses(buildinfo.From(buildinfo.MemberVPNKeysV1))
}
