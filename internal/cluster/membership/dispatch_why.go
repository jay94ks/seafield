// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"fmt"
	"math"

	"github.com/jay94ks/seafield/internal/reconcile"
)

// DispatchBlocker says why Dispatch(id, expected, jobID, index, source)
// would be refused, or "" when it would not. It reads the same conditions
// as Dispatch, for the leader's log and the joiner's error: a refused
// dispatch was only "the member directory changed" before (lab iwtest1
// 2026-12-05).
func (d Directory) DispatchBlocker(id string, expected, jobID, index uint64, source [32]byte) string {
	e, ok := d.Entry(id)
	switch {
	case !ok:
		return "no member entry " + id
	case d.Revision == math.MaxUint64:
		return "the member directory is at its last revision"
	case d.Validate() != nil:
		return fmt.Sprintf("the member directory does not validate: %v", d.Validate())
	case e.Revision != expected:
		return fmt.Sprintf("entry revision %d, report expected %d", e.Revision, expected)
	case index == 0 || index < e.NativeIndex:
		return fmt.Sprintf("configuration index %d is before the entry's %d", index, e.NativeIndex)
	case e.Ack != nil && index < e.Ack.ConfigurationIndex:
		return fmt.Sprintf("configuration index %d is before the acknowledged %d", index, e.Ack.ConfigurationIndex)
	case !d.MemberKey(source):
		return "the reporter is not a full member"
	case e.Phase != Invited && e.Phase != Promoting && e.Phase != Demoting && e.Phase != Moving:
		return fmt.Sprintf("entry phase %s does not dispatch", e.Phase)
	}
	for _, other := range d.Entries {
		if other.Job.Pending != nil && other.Job.Pending.Phase != reconcile.Prepared {
			return fmt.Sprintf("member %s (%s) has a change in flight (%s)", other.Peer.Name, other.Peer.ID, jobPhaseName(other.Job.Pending.Phase))
		}
	}
	if d.Runtime != nil {
		for _, op := range d.Runtime.Operations {
			if op.Job.Pending != nil && op.Job.Pending.Phase != reconcile.Prepared {
				return fmt.Sprintf("node operation %s %s on %s is in flight (%s)", op.ID, op.Action, op.Node, jobPhaseName(op.Job.Pending.Phase))
			}
		}
	}
	if _, err := reconcile.Dispatch(e.Job, jobID); err != nil {
		return fmt.Sprintf("job %d: %v", jobID, err)
	}
	return ""
}

func jobPhaseName(p reconcile.Phase) string {
	switch p {
	case reconcile.Prepared:
		return "prepared"
	case reconcile.Dispatched:
		return "dispatched"
	case reconcile.RecoveryRequired:
		return "recovery required"
	case reconcile.Retiring:
		return "retiring"
	}
	return fmt.Sprintf("phase %d", p)
}
