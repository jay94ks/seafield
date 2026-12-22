// SPDX-License-Identifier: Apache-2.0

package permit

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// Port is the permit of a tenant to use a range of one node's ports for tcp
// and udp ingress (ingress-l4.md 1). tcp and udp have no host name to be
// granted by domain ownership, so an administrator grants the ranges.
const Port Kind = "port"

// MaxPortPermits bounds one cluster's grants.
const MaxPortPermits = 4096

// ErrPortPermit is a grant that cannot be made or a book that does not read.
var ErrPortPermit = errors.New("port permit refused")

// ErrPortBookFull and ErrNoPortPermit are the two other refusals a caller
// tells apart from an OverlapError (the committed text of each is fixed by
// the caller, never taken from the error).
var (
	ErrPortBookFull = fmt.Errorf("%w: the book is full", ErrPortPermit)
	ErrNoPortPermit = fmt.Errorf("%w: there is no such grant", ErrPortPermit)
)

// PortPermit lets Tenant use ports Lo..Hi (both included) of Node. Node is
// the same node identifier the ingress tree places slots on.
type PortPermit struct {
	Tenant, Node string
	Lo, Hi       uint16
}

func (p PortPermit) valid() bool {
	return p.Tenant != "" && len(p.Tenant) <= 128 && p.Node != "" && len(p.Node) <= 128 && p.Lo != 0 && p.Lo <= p.Hi
}

func (p PortPermit) String() string {
	if p.Lo == p.Hi {
		return fmt.Sprint(p.Lo)
	}
	return fmt.Sprintf("%d-%d", p.Lo, p.Hi)
}

// OverlapError is a grant that crosses another one on the same node.
type OverlapError struct {
	Have           PortPermit // the grant already there
	OverLo, OverHi uint16     // where they cross
	Want           PortPermit
}

func (e *OverlapError) Error() string {
	over := PortPermit{Lo: e.OverLo, Hi: e.OverHi}
	return fmt.Sprintf("port range %s is already granted to tenant %s on node %s as %s (overlap: %s)", e.Want, e.Have.Tenant, e.Have.Node, e.Have, over)
}

func (e *OverlapError) Is(target error) bool { return target == ErrPortPermit }

// PortBook is the Raft book of port grants. Permits are sorted by node,
// then low port, and no two on one node overlap, whoever holds them.
type PortBook struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Permits  []PortPermit
}

// NewPortBook is the empty book of a cluster.
func NewPortBook(cluster [32]byte) PortBook { return PortBook{Schema: 1, Cluster: cluster} }

func comparePermits(a, b PortPermit) int {
	switch {
	case a.Node != b.Node:
		if a.Node < b.Node {
			return -1
		}
		return 1
	case a.Lo != b.Lo:
		return int(a.Lo) - int(b.Lo)
	}
	return int(a.Hi) - int(b.Hi)
}

// Validate checks the book's own shape, including that it is sorted and
// that no grants overlap.
func (b PortBook) Validate() error {
	if b.Schema != 1 || b.Cluster == ([32]byte{}) || len(b.Permits) > MaxPortPermits {
		return ErrPortPermit
	}
	for i, p := range b.Permits {
		if !p.valid() || i > 0 && comparePermits(b.Permits[i-1], p) >= 0 {
			return ErrPortPermit
		}
		if i > 0 && b.Permits[i-1].Node == p.Node && b.Permits[i-1].Hi >= p.Lo {
			return ErrPortPermit
		}
	}
	return nil
}

// Grant adds p under the revision CAS. A range that crosses a grant already
// made on the node, to any tenant including this one, is an OverlapError.
func (b PortBook) Grant(p PortPermit, expected uint64) (PortBook, error) {
	if b.Validate() != nil || expected != b.Revision || b.Revision == math.MaxUint64 || !p.valid() {
		return b, ErrPortPermit
	}
	if len(b.Permits) >= MaxPortPermits {
		return b, ErrPortBookFull
	}
	for _, have := range b.Permits {
		if have.Node != p.Node || have.Hi < p.Lo || have.Lo > p.Hi {
			continue
		}
		return b, &OverlapError{Have: have, OverLo: max(have.Lo, p.Lo), OverHi: min(have.Hi, p.Hi), Want: p}
	}
	next := b
	next.Permits = append(slices.Clone(b.Permits), p)
	slices.SortFunc(next.Permits, comparePermits)
	next.Revision++
	return next, nil
}

// Revoke removes the exact grant of tenant on node for lo..hi under the
// revision CAS.
func (b PortBook) Revoke(tenant, node string, lo, hi uint16, expected uint64) (PortBook, error) {
	if b.Validate() != nil || expected != b.Revision || b.Revision == math.MaxUint64 {
		return b, ErrPortPermit
	}
	i := slices.IndexFunc(b.Permits, func(p PortPermit) bool { return p.Tenant == tenant && p.Node == node && p.Lo == lo && p.Hi == hi })
	if i < 0 {
		return b, ErrNoPortPermit
	}
	next := b
	next.Permits = slices.Delete(slices.Clone(b.Permits), i, i+1)
	next.Revision++
	return next, nil
}

// Allows reports whether tenant may use port of node.
func (b PortBook) Allows(tenant, node string, port uint16) bool {
	return slices.ContainsFunc(b.Permits, func(p PortPermit) bool {
		return p.Tenant == tenant && p.Node == node && p.Lo <= port && port <= p.Hi
	})
}

// Checked says which grants admission looked at for tenant on node, for the
// reason log of a refusal.
func (b PortBook) Checked(tenant, node string) string {
	var have []string
	for _, p := range b.Permits {
		if p.Tenant == tenant && p.Node == node {
			have = append(have, p.String())
		}
	}
	if len(have) == 0 {
		return fmt.Sprintf("tenant %s on node %s has no port grant", tenant, node)
	}
	return fmt.Sprintf("tenant %s on node %s holds %v", tenant, node, have)
}
