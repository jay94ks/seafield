// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// VolumeSelector selects logical metadata, never a native name or host path.
type VolumeSelector struct{ App, ID string }

func (q VolumeSelector) Valid() bool { return lifecycle.ValidID(q.App) && lifecycle.ValidID(q.ID) }

// Named is Valid that also takes a tenant volume, which has no app: a
// registered volume. Only reads that serve one use it.
func (q VolumeSelector) Named() bool {
	return lifecycle.ValidID(q.ID) && (q.App == "" || lifecycle.ValidID(q.App))
}

func sameVolumeNative(a, b volumes.NativeReady) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// VolumeNative runs against the supplied committed view. Its adapter obtains
// a fresh quorum view before and after collecting the node-local observation.
// ErrNoSuchVolume and ErrVolumeOwnerNotReady are access.ErrDenied with the
// reason, returned only after the session was allowed to read the tenant:
// the volume does not exist (or was deleted), or its owner server is not
// the current member that holds it.
var (
	ErrNoSuchVolume        = fmt.Errorf("no such volume: %w", access.ErrDenied)
	ErrVolumeOwnerNotReady = fmt.Errorf("volume owner is not ready: %w", access.ErrDenied)
)

func (p Policy) VolumeNative(s state.State, session access.Session, at int64, tenant string, q VolumeSelector) (volumes.NativeReady, error) {
	if !q.Valid() {
		return volumes.NativeReady{}, access.ErrDenied
	}
	return p.VolumeUsageTarget(s, session, at, tenant, q)
}

// VolumeUsageTarget is VolumeNative for a measurement, which also serves a
// tenant volume.
func (p Policy) VolumeUsageTarget(s state.State, session access.Session, at int64, tenant string, q VolumeSelector) (volumes.NativeReady, error) {
	policy, err := p.Current(s)
	if err != nil {
		return volumes.NativeReady{}, err
	}
	p = policy
	c, err := p.Catalog(s)
	if err != nil || tenant == "" || !q.Named() || c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.Read, "") != nil {
		return volumes.NativeReady{}, access.ErrDenied
	}
	v, err := p.Volumes(s)
	if err != nil {
		return volumes.NativeReady{}, err
	}
	key := tenant + "/" + q.App + "/" + q.ID
	if q.App == "" {
		key = volumeKey(volumes.Scope{Tenant: tenant, ID: q.ID})
	}
	e, ok := v.entries[key]
	if !ok || e.State.Deleted() {
		return volumes.NativeReady{}, ErrNoSuchVolume
	}
	owner, _ := e.State.Owner()
	current, err := p.nodeOwner(s, owner.Node)
	if err != nil || !p.ownsResource(s, current, owner.Key) || e.Native.Owner != owner {
		return volumes.NativeReady{}, ErrVolumeOwnerNotReady
	}
	return e.Native, nil
}

// VolumeUsagePermit admits only the current native owner and exact registered
// materialization. A stale local DB, caller-supplied path or another member's
// key cannot authorize a scan. The return value is a source index, not a lease
// or writer permit; collecting usage has no external write effect.
func (p Policy) VolumeUsagePermit(s state.State, caller [32]byte, ready volumes.NativeReady) (uint64, error) {
	if ready.Verify() != nil || ready.Spec.Scope.Cluster != p.Cluster || !p.ownsResource(s, caller, ready.Owner.Key) {
		return 0, access.ErrDenied
	}
	v, err := p.Volumes(s)
	if err != nil {
		return 0, err
	}
	e, ok := v.entries[volumeKey(ready.Spec.Scope)]
	if !ok || e.State.Deleted() || !sameVolumeNative(e.Native, ready) {
		return 0, access.ErrDenied
	}
	owner, _ := e.State.Owner()
	current, err := p.nodeOwner(s, owner.Node)
	if err != nil || owner != ready.Owner || current != caller || s.Index() == 0 {
		return 0, access.ErrDenied
	}
	return s.Index(), nil
}
