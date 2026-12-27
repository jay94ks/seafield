// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"bytes"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// Clone is a deep copy of d: no slice or pointer is shared with d, so a
// caller may change the copy (or a value taken from it) without changing d.
// control.Policy.Members hands out clones of one decoded directory.
//
// When a field is added to Directory or to a type it holds (Entry,
// IdentityRotation, Drain, Cordon, NodeAdoption, RuntimeState, NodeOperation,
// VotingChange, Ack and the lifecycle/reconcile types below), copy it here
// too; TestDirectoryCloneCopiesEveryField fails until it is.
func (d Directory) Clone() Directory {
	n := d
	if d.Rotations != nil {
		n.Rotations = make([]IdentityRotation, len(d.Rotations))
		for i, r := range d.Rotations {
			r.Origin = bytes.Clone(r.Origin)
			r.Proof = cloneProof(r.Proof)
			n.Rotations[i] = r
		}
	}
	n.Drains = ownDrains(d.Drains)
	if d.Cordons != nil {
		n.Cordons = make([]Cordon, len(d.Cordons))
		for i, c := range d.Cordons {
			c.Origin = bytes.Clone(c.Origin)
			n.Cordons[i] = c
		}
	}
	if d.Adoptions != nil {
		n.Adoptions = make([]NodeAdoption, len(d.Adoptions))
		for i, a := range d.Adoptions {
			a.Origin = bytes.Clone(a.Origin)
			n.Adoptions[i] = a
		}
	}
	n.Lost, n.LostKinds = slices.Clone(d.Lost), slices.Clone(d.LostKinds)
	if d.Runtime != nil {
		runtime := RuntimeState{Topology: bytes.Clone(d.Runtime.Topology)}
		if d.Runtime.Operations != nil {
			runtime.Operations = make([]NodeOperation, len(d.Runtime.Operations))
			for i, op := range d.Runtime.Operations {
				op.Origin = bytes.Clone(op.Origin)
				op.Authorization = bytes.Clone(op.Authorization)
				if op.Job.Pending != nil {
					pending := *op.Job.Pending
					op.Job.Pending = &pending
				}
				runtime.Operations[i] = op
			}
		}
		n.Runtime = &runtime
	}
	if d.Entries != nil {
		n.Entries = make([]Entry, len(d.Entries))
		for i, e := range d.Entries {
			n.Entries[i] = ownEntry(e)
		}
	}
	return n
}

func cloneProof(p *lifecycle.IdentityProof) *lifecycle.IdentityProof {
	if p == nil {
		return nil
	}
	out := *p
	out.OldSignature = slices.Clone(p.OldSignature)
	out.NewSignature = slices.Clone(p.NewSignature)
	return &out
}

// ownEntry is a deep copy of e.
func ownEntry(e Entry) Entry {
	if e.Keys != nil {
		e.Keys = lifecycle.OwnIdentityTransitions(e.Keys)
	}
	if e.Voting != nil {
		voting := *e.Voting
		voting.Origin = bytes.Clone(voting.Origin)
		e.Voting = &voting
	}
	if e.Job.Pending != nil {
		pending := *e.Job.Pending
		e.Job.Pending = &pending
	}
	if e.Ack != nil {
		ack := *e.Ack
		ack.Signature = bytes.Clone(ack.Signature)
		e.Ack = &ack
	}
	e.Abort = bytes.Clone(e.Abort)
	if e.Restore != nil {
		restore := *e.Restore
		restore.Signature = bytes.Clone(restore.Signature)
		e.Restore = &restore
	}
	return e
}
