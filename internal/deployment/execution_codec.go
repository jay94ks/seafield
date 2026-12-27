// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func (e Execution) validate() error {
	if e.ValidateRefusal() != "" {
		return ErrInputs
	}
	return nil
}

// ValidateRefusal names the first check a stored execution fails, with the
// stage key where there is one; "" when it is valid. validate is this check.
func (e Execution) ValidateRefusal() string {
	stage := ""
	why := func(code string) string {
		if stage != "" {
			return code + " stage=" + stage
		}
		return code
	}
	d := e.d
	if d.Schema != 1 || !identifier(d.Operation) || d.Submitter == "" || len(d.Submitter) > 256 || d.Epoch == 0 || d.Revision < 1 || d.Closed && !d.Stopping || len(d.Stages) != len(d.Plan.Steps) {
		return why("HEADER")
	}
	if !e.validReplacement() {
		return why("REPLACEMENT")
	}
	if d.Images != nil && !validImages(e.TagImages(), d.Images) {
		return why("IMAGES")
	}
	plan, e2 := json.Marshal(d.Plan)
	if e2 != nil {
		return why("PLAN_ENCODE")
	}
	if _, e2 = DecodeBlueprint(plan); e2 != nil {
		return why("PLAN")
	}
	// DecodeBlueprint has fully validated these canonical bytes, including
	// frozen lifecycle/source metadata. Hash once for this validation call;
	// each observation/witness must still match it and verify its own signature.
	if !e.validBegun() {
		return why("BEGUN")
	}
	planDigest := sha256.Sum256(plan)
	if e.d.Begun != ([32]byte{}) {
		planDigest = e.d.Begun
	}
	for i, s := range d.Stages {
		stage = s.Key
		if s.Key != d.Plan.Steps[i].Key {
			return why("STAGE_KEY")
		}
		if s.Lost != nil && (s.Lost.Revision == 0 || d.Plan.Steps[i].Kind != "ingress" || s.Journal.Pending != nil || s.Kept != nil) {
			return why("LOST")
		}
		if s.Abandoned != nil && !validAbandoned(d.Plan.Cluster, s) {
			return why("ABANDONED")
		}
		if s.Command == nil {
			if s.Result != nil || s.Replay != nil || s.Observation != nil && (s.source() == nil || !e.validObservationForPlan(i, *s.Observation, planDigest)) || s.Noop || !bytes.Equal(goal(s.Journal), goal(reconcile.State{})) {
				return why("UNSENT_STAGE")
			}
			continue
		}
		cmd := *s.Command
		base, _ := e.preparationBase(i)
		if cmd.Actor != d.Submitter || cmd.Epoch != d.Epoch || cmd.RequestID != requestID(d.Operation, s.Key) || cmd.Key != s.Key || cmd.Kind != state.Mutate || cmd.Delete || cmd.Renew && !e.surgeTarget(i) || cmd.Target != "" || cmd.Rights != 0 || cmd.Expected != base.Revision {
			return why("COMMAND_SHAPE")
		}
		value, err := e.commandValue(i)
		if err != nil || cmd.Value != value {
			return why("COMMAND_VALUE")
		}
		if s.Result != nil && !validResult(*s.Result) {
			return why("RESULT")
		}
		if s.Noop {
			if s.Result == nil || s.Result.Code != state.Applied || cmd.Expected != s.Result.Revision || !bytes.Equal(goal(s.Journal), goal(reconcile.State{})) {
				return why("NOOP")
			}
		} else {
			j := s.Journal
			if reconcile.Validate(j) != nil || j.LastID != 1 || !j.Desired.Present || j.Desired.Spec != string(goal(cmd)) || j.Desired.Generation != j.Desired.Revision || j.Desired.Generation > e.d.Revision || j.Stopped != d.Stopping {
				return why("JOURNAL")
			}
			if j.Pending != nil {
				if s.Result != nil || j.Applied.Present || j.Pending.Target != j.Desired.Resource {
					return why("PENDING")
				}
			} else {
				if s.Result == nil {
					if !d.Stopping && s.Lost == nil || j.Applied.Present {
						return why("UNSENT_RESULT")
					}
				} else if s.Result.Code == state.Applied {
					if j.Applied != j.Desired.Resource {
						return why("APPLIED_JOURNAL")
					}
				} else if j.Applied.Present {
					return why("UNAPPLIED_JOURNAL")
				}
			}
		}
		if r := s.Replay; r != nil {
			j := s.Journal
			if s.Noop || r.Request == "" || len(r.Request) > 512 || r.Revision < j.Desired.Revision || r.Revision > d.Revision ||
				s.Result == nil && (j.Pending == nil || !r.Dispatched && j.Pending.Phase != reconcile.RecoveryRequired || r.Dispatched && j.Pending.Phase != reconcile.Dispatched && j.Pending.Phase != reconcile.RecoveryRequired) {
				return why("REPLAY")
			}
		}
		if s.Observation != nil {
			if bad := e.observationRefusal(i, *s.Observation, planDigest); bad != "" {
				return why("OBSERVATION_" + bad)
			}
		}
		if o := s.Observation; o != nil && (o.Applied && !e.activationReady(i) || o.Released && !e.CanRelease(s.Key)) {
			return why("OBSERVATION_STATE")
		}
	}
	stage = ""
	if d.Closed {
		for i, s := range d.Stages {
			stage = s.Key
			if s.Journal.Pending != nil || s.Lost == nil && s.Result != nil && s.Result.Code == state.Applied && d.Plan.Steps[i].Node != "" && (s.Observation == nil || !s.Observation.Released) {
				return why("CLOSED_STAGE")
			}
		}
	}
	if d.CompletedAt == 0 {
		if len(d.CompletionWitness) != 0 {
			return why("WITNESS_EARLY")
		}
	} else {
		if d.Replacement != nil && !d.Replacement.is(phaseComplete) {
			return why("REPLACEMENT_INCOMPLETE")
		}
		stage = ""
		witnessIndex := 0
		for i, s := range d.Stages {
			stage = s.Key
			if s.Lost == nil && (s.Result == nil || s.Result.Code != state.Applied) {
				return why("COMPLETED_RESULT")
			}
			// A listener lost before the deploy ended left no witness; one
			// lost afterwards keeps the witness it had.
			if d.Plan.Steps[i].Completion == Committed || s.Lost != nil {
				continue
			}
			if witnessIndex >= len(d.CompletionWitness) {
				return why("WITNESS_MISSING")
			}
			o := d.CompletionWitness[witnessIndex]
			witnessIndex++
			// No age bound: an unchanged fact is renewed over SFCP, not in
			// Raft, so its stored At ages while it stays live. Liveness is the
			// leader's Expired marker, which satisfies already requires unset.
			if bad := e.observationRefusal(i, o, planDigest); bad != "" {
				return why("WITNESS_" + bad)
			}
			if o.At > d.CompletedAt || o.Expired {
				return why("WITNESS_TIME")
			}
			if key, required, _, _ := e.appCheckCoordinator(); required && s.Key == key && e.appCheckOutcome(&o, d.CompletedAt) != contract.Pass {
				return why("WITNESS_APP_CHECK")
			}
			switch d.Plan.Steps[i].Completion {
			case Applied:
				if !appliedObservation(o) {
					return why("WITNESS_APPLIED")
				}
			case Healthy:
				if !o.Applied || !o.Healthy || !e.ingressAllReady(i, o) {
					return why("WITNESS_HEALTHY")
				}
			case Completed:
				if !successfulCompletion(o) {
					return why("WITNESS_COMPLETED")
				}
			case Released:
				if !o.Released {
					return why("WITNESS_RELEASED")
				}
			default:
				return why("WITNESS_COMPLETION")
			}
		}
		stage = ""
		if witnessIndex != len(d.CompletionWitness) {
			return why("WITNESS_EXTRA")
		}
	}

	return ""
}
func (e Execution) Encode() ([]byte, error) {
	if err := e.validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(e.d)
	if len(raw) > 16<<20 {
		return nil, ErrInputs
	}
	return raw, err
}
func DecodeExecution(raw []byte) (Execution, error) {
	if len(raw) > 16<<20 {
		return Execution{}, ErrInputs
	}
	var d executionRecord
	if json.Unmarshal(raw, &d) != nil {
		return Execution{}, ErrInputs
	}
	e := Execution{d: d}
	if err := e.validate(); err != nil {
		return Execution{}, err
	}
	canonical, _ := json.Marshal(d)
	if !bytes.Equal(raw, canonical) {
		return Execution{}, ErrInputs
	}
	return e, nil
}
