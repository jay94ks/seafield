// SPDX-License-Identifier: Apache-2.0

package access

import "time"

// The wait for a VPS create: how long a server may stay without running at
// its provider before it counts as failed.
const (
	DefaultVPSCreateWait = 10 * time.Minute
	MaxVPSCreateMinutes  = 24 * 60
)

// VPSPolicy is the cluster's VPS setting. Revision is the catalog ordinal of
// the last change; CreateMinutes 0 means the default.
type VPSPolicy struct {
	Revision      uint64
	CreateMinutes uint32 `json:"createMinutes,omitempty"`
}

// VPSPolicyChange is set-vps-create-timeout's payload.
type VPSPolicyChange struct {
	CreateMinutes uint32 `json:"createMinutes"`
}

// VPS is the committed setting; Revision 0 means it was never set.
func (c Catalog) VPS() VPSPolicy { return c.vps }

// CreateWait is the committed wait, or the default.
func (p VPSPolicy) CreateWait() time.Duration {
	if p.CreateMinutes == 0 {
		return DefaultVPSCreateWait
	}
	return time.Duration(p.CreateMinutes) * time.Minute
}

// SetVPSCreateMinutes changes the wait; 0 sets the default again. Only a
// system administrator may, with the setting's own CAS. A change to the
// value it already has writes nothing.
func (c Catalog) SetVPSCreateMinutes(actor string, expected uint64, minutes uint32) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if minutes > MaxVPSCreateMinutes {
		return c, ErrInvalid
	}
	if c.vps.Revision != expected {
		return c, ErrConflict
	}
	if c.vps.CreateMinutes == minutes {
		return c, nil
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	n.vps = VPSPolicy{Revision: n.revision, CreateMinutes: minutes}
	return n, nil
}
