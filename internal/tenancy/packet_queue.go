// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/network"
)

// PacketQueue is one TUN network's own packet queue setting (network yaml
// packet_queue), the same on every member. It only lowers what the node and
// tenant limits allow: the queue a member's TUN gets is
// min(node limit, tenant limit, this).
type PacketQueue struct {
	Packets int
	Bytes   int
}

// ErrPacketQueueOverLimit: a network's packet queue setting is above what
// the node or tenant limit on one of its servers allows.
var ErrPacketQueueOverLimit = errors.New("network packet queue is above the node or tenant limit")

func (p *PacketQueue) valid() bool {
	return p == nil || p.Packets >= 1 && p.Packets <= 65536 && p.Bytes >= 1 && p.Bytes <= 64<<20
}

func clonePacketQueue(p *PacketQueue) *PacketQueue {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// PacketLimits is the queue a TUN of tenant on node gets: the node-wide
// limit, the tenant's (the node-wide one stands in when the tenant has none
// there) and the network's own setting (nil: none), whichever is lowest.
// ok is false when the node has no limit or a limit belongs to another
// owner than owner.
func (q Quotas) PacketLimits(tenant, node string, owner [32]byte, set *PacketQueue) (limits network.PacketLimits, ok bool) {
	global, gok := q.Limit("", node)
	if !gok || !q.SameOwner(node, global.Owner, owner) {
		return limits, false
	}
	scoped, sok := q.Limit(tenant, node)
	if !sok || tenant == "" {
		scoped = global
	} else if !q.SameOwner(node, scoped.Owner, owner) {
		return limits, false
	}
	return PacketQueueLimits(global, scoped, set), true
}

// PacketQueueLimits is the one rule for a TUN's queue: the lowest of the
// node-wide limit, the tenant's limit and the network's own setting (nil:
// none). Every place that sizes a TUN queue or checks one uses it, so the
// permit sfcd checks and the queue it opens agree.
func PacketQueueLimits(global, scoped NodeLimit, set *PacketQueue) network.PacketLimits {
	limits := network.PacketLimits{QueuePackets: min(global.PacketQueuePackets, scoped.PacketQueuePackets), QueueBytes: min(global.PacketQueueBytes, scoped.PacketQueueBytes)}
	if set != nil {
		limits.QueuePackets, limits.QueueBytes = min(limits.QueuePackets, set.Packets), min(limits.QueueBytes, set.Bytes)
	}
	return limits
}

// admitPacketQueue refuses a setting above the node or tenant limit of a
// member's server (PACKET_QUEUE_OVER_LIMIT), so a setting never claims more
// than the limits it sits under.
func (q Quotas) admitPacketQueue(v Network, set *PacketQueue) error {
	if set == nil {
		return nil
	}
	limits, ok := q.PacketLimits(v.Tenant, v.Node, v.Owner, nil)
	if !ok {
		return ErrPolicy
	}
	if set.Packets > limits.QueuePackets || set.Bytes > limits.QueueBytes {
		return fmt.Errorf("%w: %w: server %s allows %d packets, %d bytes", ErrPolicy, ErrPacketQueueOverLimit, v.Node, limits.QueuePackets, limits.QueueBytes)
	}
	return nil
}

// SetPacketQueue sets (nil: clears) a tenant TUN network's packet queue on
// every member in place (set-network-packet-queue), like SetToggle: no
// address, pool, device or member revision changes; the networks revision
// is the CAS.
func (n Networks) SetPacketQueue(c access.Catalog, quotas Quotas, actor string, expected uint64, tenant, name string, set *PacketQueue) (Networks, error) {
	if !validID(tenant) || !validID(name) || !set.valid() {
		return n, ErrPolicy
	}
	if expected != n.revision {
		return n, access.ErrConflict
	}
	var members []Network
	for _, v := range n.networks {
		if v.Tenant == tenant && v.Logical == name {
			members = append(members, v)
		}
	}
	if len(members) == 0 {
		return n, ErrPolicy
	}
	for _, v := range members {
		if c.Authorize(actor, tenant, access.ManageNetwork, v.Node) != nil {
			return n, access.ErrDenied
		}
		if v.System || v.Draining || v.PendingChange != 0 {
			return n, ErrPolicy
		}
		if err := quotas.admitPacketQueue(v, set); err != nil {
			return n, err
		}
	}
	if samePacketQueue(members[0].PacketQueue, set) {
		return n, access.ErrConflict
	}
	q, err := n.clone()
	if err != nil {
		return n, err
	}
	for _, v := range members {
		v.PacketQueue = clonePacketQueue(set)
		q.networks[key(v.Tenant, v.ID)] = ownNetwork(v)
	}
	return q, nil
}

func samePacketQueue(a, b *PacketQueue) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
