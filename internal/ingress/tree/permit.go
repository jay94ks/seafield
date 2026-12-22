// SPDX-License-Identifier: Apache-2.0

package tree

// Permit reasons of a slot that lost its place (shown by `ingress tree`,
// logged once on change; fixed text, no values).
const (
	PermitNoDomain = "no registered domain covers the host"
	PermitPending  = "the host waits for approval"
	PermitNotOwner = "the owner of the place no longer allows this owner"
)

// SlotPermit asks the write rule, with the slot's owner as the actor,
// whether the slot may still stand where it is. A cluster-owned slot (an
// admin wrote it) needs only a place; a tenant or app slot needs the owner
// of the deepest covering point to allow it and no pending host above it.
// reason is empty when permitted. L4 seats and internal slots have no
// domain: the port grant (AdmitL4) covers seats, so they are permitted
// here.
func SlotPermit(points map[string]Point, s Slot) (ok bool, reason string) {
	if s.Internal || s.Address.L4() {
		return true, ""
	}
	o, _, found := deepestOwner(points, s.Address)
	switch {
	case !found:
		return false, PermitNoDomain
	case pendingCovers(points, s.Address):
		return false, PermitPending
	case s.Owner.Kind == OwnerCluster:
		return true, ""
	case !ownerMayWriteUnder(s.Owner, o):
		return false, PermitNotOwner
	}
	return true, ""
}

// Permitted reports whether the slot may serve, and why not. It is
// computed once per built view, not per request.
func (v *View) Permitted(slotID string) (bool, string) {
	if r, no := v.unpermitted[slotID]; no {
		return false, r
	}
	return true, ""
}

// Unpermitted lists the slots without permission with their reasons.
func (v *View) Unpermitted() map[string]string { return v.unpermitted }

func (v *View) computePermits() {
	for id, s := range v.tree.Slots {
		if ok, r := SlotPermit(v.tree.Points, s); !ok {
			if v.unpermitted == nil {
				v.unpermitted = map[string]string{}
			}
			v.unpermitted[id] = r
		}
	}
}
