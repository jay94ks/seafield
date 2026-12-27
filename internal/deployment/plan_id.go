// SPDX-License-Identifier: Apache-2.0

package deployment

// A deploy planned again while it held for its image tags can run a plan with
// other bytes than the one it began with. It stays the same deploy: what asks
// which deploy this is uses PlanID, what asks what is in the plan uses the
// plan's own digest.

// PlanID is the digest of the plan the deploy began with.
func (e Execution) PlanID() [32]byte {
	if e.d.Begun != ([32]byte{}) {
		return e.d.Begun
	}
	return (Blueprint{e.d.Plan}).Digest()
}

// validBegun reports whether e.d.Begun is one planning again could have
// written: only on an execution that no longer holds, naming another plan.
func (e Execution) validBegun() bool {
	return e.d.Begun == ([32]byte{}) || e.d.TagHold == nil && e.d.Begun != (Blueprint{e.d.Plan}).Digest()
}
