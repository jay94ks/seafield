// SPDX-License-Identifier: Apache-2.0

package network

import "crypto/sha256"

// VirtualOwner is the owner key of the endpoints of a virtual app's users
// (the VPN addresses). A user's address is not on one node: the node that
// carries it is the anchor, which is live and moves. So the committed policy
// names this key as the owner, and which node answers for it is a live
// choice of the packet plan, replaced without a Raft write.
//
// It is the hash of the cluster and the app, domain separated from every other
// hash of the cluster. Nobody holds a private key for it, so no session can
// authenticate as it and it is never a member: the plan accepts it only as an
// endpoint owner, never as a wire key.
func VirtualOwner(cluster, app [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("sfc/vpn/virtual-owner/v1\x00"))
	h.Write(cluster[:])
	h.Write(app[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}
