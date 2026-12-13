// SPDX-License-Identifier: Apache-2.0

package control

import (
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

// projectionMemo keeps the last ResourceProjection of one exact committed
// tree. Idle reconcile passes and app checks project the same state many
// times (lab 2026-11-30 jay2: projectResources ~6.5% of a core, much of it
// one full projection per AppBindingPermit). The key is the exact immutable
// object tree plus the index, module epoch and every Policy input, so a hit
// is the same pure computation. Failures are never kept; eviction changes
// cost only.
//
// Policy.ID does not cover Policy.Issuers. That is safe here: projection
// never reads Issuers (only session issuer checks do, through
// Policy.Issuer), and the runtime derives Issuers from the members book of
// the same tree (Policy.Current). If projection ever starts to read
// Issuers, add them to this key.
type projectionMemo struct {
	policy       [32]byte
	genesis      config.Peer
	tree         state.ObjectsID
	index, epoch uint64
	projection   *ResourceProjection
}

var projectionReads atomic.Pointer[projectionMemo]

// projectionBuilds counts every ProjectResources run; ProjectionBuilds exposes
// it so a test can prove a repeated read at one state index builds the
// projection once.
var projectionBuilds atomic.Uint64

// ProjectionBuilds is how many shared projections were built so far.
func ProjectionBuilds() uint64 { return projectionBuilds.Load() }

// ReadProjection is readOnlyProjection for runtime readers outside control.
// The result is borrowed: never change it or anything it reaches.
func (p Policy) ReadProjection(s state.State) (*ResourceProjection, error) {
	return p.readOnlyProjection(s)
}

// BorrowedProjection is ReadProjection by value, for a caller that only reads:
// it may copy the struct but must never change a map, slice or
// NetworkAuthority it reaches (they are shared with every other reader of the
// same committed state).
func (p Policy) BorrowedProjection(s state.State) (ResourceProjection, error) {
	projection, err := p.readOnlyProjection(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	return *projection, nil
}

// readOnlyProjection is ProjectResources(s) shared between callers. The
// result is borrowed: a caller must never change it or anything it reaches
// (maps, slices, NetworkAuthority). Use ProjectResources for an owned copy.
func (p Policy) readOnlyProjection(s state.State) (*ResourceProjection, error) {
	id, tree, index, epoch := p.ID(), s.ObjectsID(), s.Index(), s.ModuleEpoch()
	if m := projectionReads.Load(); m != nil && m.policy == id && m.genesis == p.Genesis && m.tree == tree && m.index == index && m.epoch == epoch {
		return m.projection, nil
	}
	base, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return nil, err
	}
	volumes, err := p.Volumes(s)
	if err != nil {
		return nil, err
	}
	projection, err := p.projectResourcesShared(s, base, apps, volumes)
	if err != nil {
		return nil, err
	}
	projectionReads.Store(&projectionMemo{id, p.Genesis, tree, index, epoch, &projection})
	return &projection, nil
}
