// SPDX-License-Identifier: Apache-2.0

// Package rolebudget is one node's resource budget shared by the roles it
// plays (next-version/relay-0.2.md 2-2): ingress gateway, relay and VPN
// entrance are independent toggles, and a small setup runs several on one
// node. There are two units, split by the same rules: connections (the
// total is the node's MaxIngressConnections quota) and buffer bytes (the
// total is IngressBufferBytes, the node's ingress memory budget). Each open
// item charges a Cost of both: one connection and what its buffers hold (an
// HTTP or L4 connection or udp flow for ingress, a transit flow for relay, a
// VPN peer for VPN). App startup (the role-budget
// module step) makes the one budget and hands it to the ingress side
// (internal/ingress SetRoleBudget) and the transit flow table (sfcp
// SetFlowCharger); the VPN peer table charges it when sfvd lands.
//
// The rules:
//   - A role's share is the node's total split among the roles that are on,
//     equally unless the operator gave it a fraction. With the usual three
//     roles an equal share is a third, so the quarter each role should have
//     (MinShare) only fails when an operator fraction takes more than
//     1 - MinShare for another role; that is the operator's choice.
//   - Switching a role on or off moves the others' shares at once (live).
//   - A role that overflows is refused its own new use only; it never takes
//     from another role's share, and a share that shrinks below the use in
//     flight refuses new use without closing what is open.
//   - The budget never judges what a permit allows: permits are checked per
//     kind (internal/permit) and one kind never widens another.
package rolebudget

import (
	"errors"
	"sync"
)

// Role is one thing a node does with the shared budget.
type Role string

// The roles of relay-0.2.md 2-2.
const (
	Ingress Role = "ingress"
	Relay   Role = "relay"
	VPN     Role = "vpn"
)

// MinShare is the fraction of the total each role on the node should have;
// the equal split of up to four roles meets it.
const MinShare = 0.25

var (
	ErrRoleOff   = errors.New("the role is off on this node")
	ErrOverShare = errors.New("the role's share of the node budget is used up")
	ErrFraction  = errors.New("a role's fraction is outside (0, 1], or the fractions pass 1")
)

// Cost is what one open item takes: a connection and the bytes of buffer it
// holds. A zero field charges nothing of that unit.
type Cost struct{ Conns, Bytes int64 }

// Budget is the node's budget. The zero value is not usable; use New.
type Budget struct {
	mu    sync.Mutex
	total Cost
	on    map[Role]bool
	frac  map[Role]float64 // operator fractions, absent = equal split
	used  map[Role]Cost
}

// New is a budget of the node's connection quota and buffer-byte budget.
func New(conns, bytes int64) *Budget {
	return &Budget{total: Cost{conns, bytes}, on: map[Role]bool{}, frac: map[Role]float64{}, used: map[Role]Cost{}}
}

// SetTotal changes the node's totals (a node.yaml or quota change).
func (b *Budget) SetTotal(conns, bytes int64) {
	b.mu.Lock()
	b.total = Cost{conns, bytes}
	b.mu.Unlock()
}

// Enable and Disable switch a role. Disabling keeps what is in use until it
// is released, and refuses new use.
func (b *Budget) Enable(r Role) { b.mu.Lock(); b.on[r] = true; b.mu.Unlock() }

func (b *Budget) Disable(r Role) { b.mu.Lock(); delete(b.on, r); b.mu.Unlock() }

// SetFraction gives a role a fixed fraction of both totals; 0 returns it to
// the equal split. The fractions of all roles may not pass 1.
func (b *Budget) SetFraction(r Role, f float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if f < 0 || f > 1 {
		return ErrFraction
	}
	if f == 0 {
		delete(b.frac, r)
		return nil
	}
	sum := f
	for k, v := range b.frac {
		if k != r {
			sum += v
		}
	}
	if sum > 1+1e-9 {
		return ErrFraction
	}
	b.frac[r] = f
	return nil
}

// fractions is each role's fraction of the total (b.mu held): the fixed
// fractions of the roles that are on, then the rest split equally among the
// others. Both units use the same fractions.
func (b *Budget) fractions() map[Role]float64 {
	out := map[Role]float64{}
	var free []Role
	left := 1.0
	for r := range b.on {
		if f, ok := b.frac[r]; ok {
			out[r] = f
			left -= f
		} else {
			free = append(free, r)
		}
	}
	if len(free) > 0 {
		each := max(left, 0) / float64(len(free))
		for _, r := range free {
			out[r] = each
		}
	}
	return out
}

func (b *Budget) share(r Role) Cost {
	f := b.fractions()[r]
	return Cost{int64(f * float64(b.total.Conns)), int64(f * float64(b.total.Bytes))}
}

// Share is the role's share now, zero when it is off.
func (b *Budget) Share(r Role) Cost {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.share(r)
}

// Use takes c for r, or says why not: either unit past the role's share
// refuses the whole cost. It only ever looks at r's own share and use.
func (b *Budget) Use(r Role, c Cost) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.on[r] {
		return ErrRoleOff
	}
	u, sh := b.used[r], b.share(r)
	if u.Conns+c.Conns > sh.Conns || u.Bytes+c.Bytes > sh.Bytes {
		return ErrOverShare
	}
	b.used[r] = Cost{u.Conns + c.Conns, u.Bytes + c.Bytes}
	return nil
}

// Release gives c of r back.
func (b *Budget) Release(r Role, c Cost) {
	b.mu.Lock()
	u := b.used[r]
	b.used[r] = Cost{max(u.Conns-c.Conns, 0), max(u.Bytes-c.Bytes, 0)}
	b.mu.Unlock()
}

// Used is what r holds now.
func (b *Budget) Used(r Role) Cost {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used[r]
}
