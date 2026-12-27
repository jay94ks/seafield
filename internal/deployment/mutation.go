// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// Mutation is a consumer of A2 for one immutable management request. It never
// automatically retries Unknown or treats an absent/expired ledger as NotApplied.
type Mutation struct {
	Command state.Command
	Journal reconcile.State
	Result  *state.Result
	Replay  *MutationReplay `json:",omitempty"`
	// A refused removal command never ran, so it is made again under a new
	// request ID. Attempt numbers the ID and only grows; Tries counts the
	// commands since the last `down` and LastRefused the code of the latest.
	Attempt     uint32     `json:",omitempty"`
	Tries       uint8      `json:",omitempty"`
	LastRefused state.Code `json:",omitempty"`
}

// removalTries bounds the commands one `down` makes for a refused phase.
const removalTries = 3

// is reports whether the mutation's command is want, at its own attempt.
func (m Mutation) is(want state.Command) bool {
	want.RequestID = attemptID(want.RequestID, m.Attempt)
	return m.Command == want
}

func attemptID(id string, attempt uint32) string {
	id, _, _ = strings.Cut(id, "~")
	if attempt == 0 {
		return id
	}
	return id + "~" + strconv.FormatUint(uint64(attempt), 10)
}

// again is the mutation's next command, not yet sent.
func (m Mutation) again(revision uint64) (Mutation, error) {
	cmd := m.Command
	cmd.RequestID = attemptID(cmd.RequestID, m.Attempt+1)
	n, err := newMutation(cmd, revision)
	n.Attempt, n.Tries, n.LastRefused = m.Attempt+1, m.Tries, m.LastRefused
	return n, err
}

// retries reports whether a refusal with code is answered by another command:
// not the same code twice, and not past removalTries.
func (m Mutation) retries(code state.Code) bool {
	return code != state.Applied && code != m.LastRefused && m.Tries+1 < removalTries
}

// MutationReplay is a single explicit authorization to send the SAME immutable
// Raft command again. It never asserts NotApplied and never authorizes native
// effects directly. The command's retained ledger identity still deduplicates it.
type MutationReplay struct {
	Request    string
	Revision   uint64
	Dispatched bool
}

func (m Mutation) Dispatchable() bool {
	return m.Result == nil && m.Journal.Pending != nil &&
		(m.Journal.Pending.Phase == reconcile.Prepared ||
			m.Journal.Pending.Phase == reconcile.RecoveryRequired && m.Replay != nil && !m.Replay.Dispatched)
}

func newMutation(cmd state.Command, revision uint64) (Mutation, error) {
	j, err := reconcile.SetDesired(reconcile.State{}, reconcile.Desired{Revision: revision, Resource: reconcile.Resource{Generation: revision, Present: true, Spec: string(goal(cmd))}})
	if err != nil {
		return Mutation{}, err
	}
	j, _, err = reconcile.Plan(j)
	return Mutation{Command: cmd, Journal: j}, err
}
func (m Mutation) copy() Mutation {
	raw, _ := json.Marshal(m)
	var n Mutation
	_ = json.Unmarshal(raw, &n)
	return n
}
func (m Mutation) dispatch() (Mutation, error) {
	if m.Result != nil || m.Journal.Pending == nil {
		return m, ErrInputs
	}
	if m.Journal.Pending.Phase == reconcile.RecoveryRequired && m.Replay != nil && !m.Replay.Dispatched {
		n := m.copy()
		// Preserve the original pending ID/target/command and its Unknown
		// history. This is an explicitly authorized transmission, not reset.
		n.Journal.Pending.Phase = reconcile.Dispatched
		n.Replay.Dispatched = true
		return n, nil
	}
	j, err := reconcile.Dispatch(m.Journal, m.Journal.Pending.ID)
	if err != nil {
		return m, err
	}
	n := m.copy()
	n.Journal = j
	return n, nil
}
func (m Mutation) uncertain() (Mutation, error) {
	if m.Result != nil || m.Journal.Pending == nil {
		return m, ErrInputs
	}
	j, err := reconcile.Settle(m.Journal, m.Journal.Pending.ID, reconcile.EffectUnknown)
	if err != nil {
		return m, err
	}
	n := m.copy()
	n.Journal = j
	return n, nil
}

// settle closes the mutation with the result its object records, or, for a
// command that did not apply, with the refusal the owner was answered.
func (m Mutation) settle(shared state.State, refused *state.Code) (Mutation, error) {
	r, applied := AppliedResult(shared, m.Command)
	if applied && refused != nil {
		return m, ErrInputs
	}
	if !applied && refused != nil {
		o := shared.Object(m.Command.Key)
		r = state.Result{Code: *refused, Index: shared.Index(), Revision: o.Revision, Generation: o.Generation}
	}
	if !applied && (refused == nil || *refused == state.Applied) || !validResult(r) {
		return m, inputError("ORIGINAL_RESULT_UNKNOWN", m.Command.Key)
	}
	if m.Result != nil {
		if *m.Result == r {
			return m, nil
		}
		return m, ErrInputs
	}
	if m.Journal.Pending == nil {
		return m, ErrInputs
	}
	outcome := reconcile.EffectNotApplied
	if r.Code == state.Applied {
		outcome = reconcile.EffectApplied
	}
	j, err := reconcile.Settle(m.Journal, m.Journal.Pending.ID, outcome)
	if err != nil {
		return m, err
	}
	n := m.copy()
	n.Journal = j
	n.Result = &r
	return n, nil
}
func (m Mutation) valid() bool {
	j := m.Journal
	if m.Replay != nil && (m.Replay.Request == "" || len(m.Replay.Request) > 512 || m.Replay.Revision < j.Desired.Revision ||
		m.Result == nil && (j.Pending == nil || !m.Replay.Dispatched && j.Pending.Phase != reconcile.RecoveryRequired ||
			m.Replay.Dispatched && j.Pending.Phase != reconcile.Dispatched && j.Pending.Phase != reconcile.RecoveryRequired)) {
		return false
	}
	if reconcile.Validate(j) != nil || j.LastID != 1 || j.Stopped || !j.Desired.Present || j.Desired.Spec != string(goal(m.Command)) || j.Desired.Generation != j.Desired.Revision {
		return false
	}
	if m.Result == nil {
		return j.Pending != nil && !j.Applied.Present && j.Pending.Target == j.Desired.Resource
	}
	return validResult(*m.Result) && j.Pending == nil && (m.Result.Code == state.Applied && j.Applied == j.Desired.Resource || m.Result.Code != state.Applied && !j.Applied.Present)
}
