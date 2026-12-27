// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/refusal"
	"github.com/jay94ks/seafield/internal/schema"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

type ObjectRef struct {
	Key                  string
	Revision, Generation uint64
}

// GoalCommand is shared declaration metadata. A real module adapter must verify
// the typed goal, refs, current input/writer gates and native ownership before
// effect. It is not the existing legacy ContainerSpec or a claim of readiness.
type GoalCommand struct {
	ResourceKeys                        []lifecycle.IdentityTransition `json:",omitempty"`
	Follow                              []string                       `json:",omitempty"` // explicit Ingress backend identities, not lifetime dependencies
	ServiceSet                          bool                           `json:",omitempty"` // an ingress whose service list is no part of its native identity
	Lifecycle                           *schema.Lifecycle              `json:",omitempty"`
	Activation                          []Dependency                   `json:",omitempty"`
	Schema                              uint8
	Cluster                             [32]byte
	Tenant, App, Deployment, Kind, Node string
	Owner                               [32]byte
	Config                              json.RawMessage
	Dependencies                        []ObjectRef
}
type StageRecord struct {
	// Lost marks a listener step whose node was removed by force. Nothing
	// more is sent for it and the deploy does not wait for it.
	Lost     *Loss  `json:",omitempty"`
	Previous *Claim `json:",omitempty"` // original native held until positive replacement closure
	// Kept is the committed listener of an ingress step that a surge
	// replacement changes in a later step (app-surge-ingress): it keeps
	// serving and reports until the step's command is made.
	Kept *Claim `json:",omitempty"`
	// Abandoned is the generation a taken-over rollout applied for this
	// stage (takeover.go).
	Abandoned   *AbandonedGeneration `json:",omitempty"`
	Key         string
	Command     *state.Command
	Journal     reconcile.State // A2 journals the management submission, not native Ready
	Result      *state.Result
	Noop        bool
	Observation *Observation
	// Replay is an explicit authorization to send the same Command again
	// after its first send was left Unknown.
	Replay *MutationReplay `json:",omitempty"`
}

type executionRecord struct {
	Replacement              *replacementExecution `json:",omitempty"`
	Schema                   uint8
	Plan                     blueprintRecord
	Operation, Submitter     string
	Epoch, Revision          uint64
	Paused, Stopping, Closed bool
	// Facts: the run began after the observation-facts activation
	// (AppObservationFactsV1); its owner observations take the fact-only form.
	Facts             bool `json:",omitempty"`
	CompletedAt       uint64
	CompletionWitness []Observation
	Stages            []StageRecord
	// Images: the deploy's tag resolutions (execution_images.go), nil until
	// resolved.
	Images []ImageResolution `json:",omitempty"`
	// Begun: the digest of the plan a deploy planned again began with
	// (plan_id.go).
	Begun [32]byte `json:",omitzero"`
	// TagHold: a begin-app deploy holding every step until its tags are
	// resolved, to re-plan the Tasks whose tag moved (tag_replan.go).
	TagHold *tagHold `json:",omitempty"`
	// TagMoved: the Tasks the deploy replaced because their tag moved.
	TagMoved []TagMove `json:",omitempty"`
	// ServiceSets: the ingress steps whose command carries ServiceSet, their
	// service list no part of the native's identity (ingress_service_set.go).
	// Kept beside the plan so the plan's digest stays what the document
	// compiles to.
	ServiceSets []string `json:",omitempty"`
	// AsideAddresses: the deploy began with app-takeover-addresses
	// (AbandonedAside).
	AsideAddresses bool `json:",omitempty"`
}

// Execution shares an immutable private record with read-only Inventory views.
// Every transition must clone before writing; public mutable values are owned
// copies, so neither another reader nor the original Inventory can be changed.
type Execution struct {
	d executionRecord
	// appTaskStarts is not stored: the entry being applied records starts
	// of stopped app Tasks (WithAppTaskStarts).
	appTaskStarts bool
	// left is read from the Inventory (withLeftRoutes), never stored: for
	// each listener step, the originals a running retirement stops that the
	// plan no longer has.
	left map[string][]ObjectRef
}

func NewExecution(b Blueprint, c access.Catalog, ctx PlanningContext, operation, submitter string, epoch uint64) (Execution, error) {
	if !identifier(operation) || submitter == "" || len(submitter) > 256 || epoch == 0 {
		return Execution{}, ErrInputs
	}
	if e := b.ValidateCurrent(c, ctx); e != nil {
		return Execution{}, e
	}
	e := Execution{d: executionRecord{Schema: 1, Plan: b.d, Operation: operation, Submitter: submitter, Epoch: epoch, Revision: 1, Facts: ctx.Features[FeatureObservationFacts], AsideAddresses: ctx.Features[FeatureTakeoverAddresses]}}
	for _, s := range b.Steps() {
		e.d.Stages = append(e.d.Stages, StageRecord{Key: s.Key})
	}
	return e.cloneAt(1)
}
func (e Execution) cloneAt(revision uint64) (Execution, error) {
	raw, err := json.Marshal(e.d)
	if err != nil {
		return e, err
	}
	var d executionRecord
	if json.Unmarshal(raw, &d) != nil {
		return e, ErrInputs
	}
	d.Revision = revision
	return Execution{d: d, left: e.left}, nil
}
func (e Execution) clone() (Execution, error) {
	if e.d.Schema != 1 || e.d.Revision == ^uint64(0) {
		return e, ErrInputs
	}
	return e.cloneAt(e.d.Revision + 1)
}
func (e Execution) Revision() uint64 { return e.d.Revision }

// FeatureObservationFacts is the PlanningContext feature of a cluster whose
// observation-facts activation has been committed (AppObservationFactsV1):
// an execution begun with it takes fact-only observations (Observation.Facts).
const FeatureObservationFacts = "observation-facts"

// Facts reports whether e takes fact-only owner observations.
func (e Execution) Facts() bool { return e.d.Facts }

// OpenOldForm reports whether the active execution of a is still open and
// began before the observation-facts activation.
func (a Inventory) OpenOldForm() bool {
	return a.d.Active != nil && !a.d.Active.Facts && !a.d.Active.Closed
}
func (e Execution) index(key string) int {
	return slices.IndexFunc(e.d.Stages, func(s StageRecord) bool { return s.Key == key })
}
func (e Execution) Stage(key string) (StageRecord, bool) {
	i := e.index(key)
	if i < 0 {
		return StageRecord{}, false
	}
	raw, _ := json.Marshal(e.d.Stages[i])
	var s StageRecord
	_ = json.Unmarshal(raw, &s)
	return s, true
}

// StageCommand is the part of a stage record that binds it to its command:
// copies only, so a reader cannot change the execution it came from.
type StageCommand struct {
	Command *state.Command
	Result  *state.Result
	// Pending is the pending operation's phase; HasPending says whether
	// there is one.
	Pending    reconcile.Phase
	HasPending bool
}

// StageCommand reads key's command binding without the JSON copy Stage
// makes of the whole record (state validation reads every step of every
// app on each entry).
func (e Execution) StageCommand(key string) (StageCommand, bool) {
	i := e.index(key)
	if i < 0 {
		return StageCommand{}, false
	}
	r := e.d.Stages[i]
	var out StageCommand
	if r.Command != nil {
		c := *r.Command
		out.Command = &c
	}
	if r.Result != nil {
		res := *r.Result
		out.Result = &res
	}
	if r.Journal.Pending != nil {
		out.Pending, out.HasPending = r.Journal.Pending.Phase, true
	}
	return out, true
}

// StageDigest names the stage record a member planned a stage report
// against. A stage report applies while that record is unchanged, however far
// the rest of the app has moved; "" when key is not a stage.
func (e Execution) StageDigest(key string) string {
	i := e.index(key)
	if i < 0 {
		return ""
	}
	raw, _ := json.Marshal(e.d.Stages[i])
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func requestID(operation, key string) string {
	h := sha256.Sum256([]byte(key))
	return operation + "/" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:]))
}
func (s Step) Action() access.Action {
	action := access.Deploy
	switch s.Kind {
	case "bridge", "tunnel", "network-ref":
		action = access.ManageNetwork
	case "dns":
		action = access.ManageServices
	case "volume":
		action = access.ManageVolumes
	case "namespace":
		action = access.ManageSecrets
	case "registry":
		action = access.ManageRegistry
	case "route":
		action = access.ManageRoutes
	case "delivery":
		action = access.ManageCD
	}
	return action
}

func (e Execution) authorize(c access.Catalog, i int) error {
	b := e.d.Plan
	s := b.Steps[i]
	action := s.Action()
	if err := c.Authorize(b.Actor, b.Tenant, action, Blueprint{b}.StepNode(s)); err != nil {
		return err
	}
	if s.Kind == "task" {
		var service ComposeService
		if json.Unmarshal(s.Goal, &service) != nil {
			return ErrInputs
		}
		if _, err := c.CheckImageRef(b.Actor, b.Tenant, s.Node, service.Image); err != nil {
			return err
		}
	}

	if s.Kind == "registry" {
		var r RegistryDeclaration
		if json.Unmarshal(s.Goal, &r) != nil {
			return ErrInputs
		}
		if _, err := c.CheckImage(b.Actor, b.Tenant, s.Node, r.Image); err != nil {
			return err
		}
	}
	return nil
}
func (e Execution) satisfies(i int, condition Condition, now uint64) bool {
	s := e.d.Stages[i]
	if s.Lost != nil {
		return true
	}
	if s.Result == nil || s.Result.Code != state.Applied {
		return false
	}
	if condition == Committed {
		return true
	}
	o := s.Observation
	if o == nil || !o.Live(now) {
		return false
	}
	switch condition {
	case Applied:
		return appliedObservation(*o)
	case Healthy:
		return o.Applied && o.Healthy && e.ingressAllReady(i, *o)
	case Completed:
		return successfulCompletion(*o)
	case Released:
		return o.Released && o.Stopped && o.Pins == 0 && (e.d.Plan.Steps[i].Retain && o.Retained || !e.d.Plan.Steps[i].Retain && o.Gone)
	}
	return false
}
func (e Execution) dependencies(i int, now uint64) bool {
	if !e.imagesReady(i) {
		return false
	}
	for _, d := range e.d.Plan.Steps[i].Dependencies {
		if ingressIdentity(e.d.Plan.Steps[i], d.Key) {
			continue // backend availability is observed independently by the listener
		}
		index := e.index(d.Key)
		if index < 0 || !e.satisfies(index, d.Condition, now) {
			return false
		}
	}
	return true
}

// Waiting describes up to limit steps that have no command yet (or are only
// prepared), with their server and unmet dependencies.
func (e Execution) Waiting(now uint64, limit int) []string {
	var out []string
	for _, pending := range e.CloseWaiting(now) {
		if len(out) == limit {
			return append(out, "...")
		}
		out = append(out, "removed ingress lines close after "+pending)
	}
	for _, pending := range e.SurgeWaiting(now) {
		if len(out) == limit {
			return append(out, "...")
		}
		out = append(out, "the old containers stop after "+pending)
	}
	_, fetching, _ := e.Fetching()
	held := map[string]bool{}
	for _, image := range fetching {
		held[image.Task] = true
		if len(out) == limit {
			return append(out, "...")
		}
		out = append(out, image.Task+" on "+image.Node+WaitingImage+image.Image)
	}
	for i, step := range e.d.Plan.Steps {
		s := e.d.Stages[i]
		if held[step.Key] || fetching != nil && !e.ReplacementAllows(step.Key) || s.Result != nil || s.Command != nil && (s.Journal.Pending == nil || s.Journal.Pending.Phase != reconcile.Prepared) {
			continue
		}
		if len(out) == limit {
			out = append(out, "...")
			break
		}
		if pending := e.WaitingOn(step.Key, now); len(pending) > 0 {
			out = append(out, fmt.Sprintf("%s on %s waits on %s", step.Key, step.Node, strings.Join(pending, ", ")))
			continue
		}
		out = append(out, fmt.Sprintf("%s on %s is ready; its server has not started it (see that server's log)", step.Key, step.Node))
	}
	return out
}

// WaitingImage joins "TASK on NODE" and the image in the Waiting line of a
// Task whose old container keeps running until its server has that image.
const WaitingImage = ": the old container keeps running until the server has image "

// WaitingOn describes the dependencies of key that do not yet meet their
// condition, for logs and status only; admission still uses dependencies.
func (e Execution) WaitingOn(key string, now uint64) []string {
	i := e.index(key)
	if i < 0 {
		return nil
	}
	var out []string
	if !e.imagesReady(i) {
		out = append(out, "image tag resolution")
	}
	for _, d := range e.d.Plan.Steps[i].Dependencies {
		if ingressIdentity(e.d.Plan.Steps[i], d.Key) {
			continue
		}
		j := e.index(d.Key)
		if j < 0 {
			out = append(out, d.Key+" (not in the plan)")
			continue
		}
		if e.satisfies(j, d.Condition, now) {
			continue
		}
		s := e.d.Stages[j]
		why := "no result yet"
		switch {
		case s.Result != nil && s.Result.Code != state.Applied:
			why = fmt.Sprintf("result %v", s.Result.Code)
		case s.Result != nil && s.Observation == nil:
			why = "not observed yet"
		case s.Result != nil && s.Observation.At > now:
			why = "observed in the future"
		case s.Result != nil && s.Observation.Expired:
			why = fmt.Sprintf("owner stopped reporting %ds ago", now-s.Observation.At)
		case s.Result != nil:
			why = "observed, not yet " + string(d.Condition)
		}
		out = append(out, fmt.Sprintf("%s (%s %s: %s)", d.Key, e.d.Plan.Steps[j].Node, d.Condition, why))
	}
	return out
}
func (e Execution) commandValue(i int) (string, error) {
	b := e.d.Plan
	s := b.Steps[i]
	g := GoalCommand{Schema: 1, Cluster: b.Cluster, Tenant: b.Tenant, App: b.App, Deployment: b.Deployment, Kind: s.Kind, Node: s.Node, Owner: s.Owner, Config: bytes.Clone(s.Goal), Activation: slices.Clone(s.Activation)}
	if n := b.Nodes[s.Node]; n.Key == s.Owner {
		g.ResourceKeys = lifecycle.OwnIdentityTransitions(n.ResourceKeys)
	}
	if s.Kind == "ingress" {
		g.Follow = slices.Clone(s.Identity)
		g.ServiceSet = slices.Contains(e.d.ServiceSets, s.Key)
	}
	for _, d := range s.Dependencies {
		if ingressIdentity(s, d.Key) {
			continue
		}
		j := e.index(d.Key)
		if j < 0 || e.d.Stages[j].Result == nil || e.d.Stages[j].Result.Code != state.Applied {
			return "", ErrInputs
		}
		r := e.d.Stages[j].Result
		ref := ObjectRef{d.Key, r.Revision, r.Generation}
		for _, stable := range s.Stable {
			if stable.Key == d.Key {
				if stable.Generation != r.Generation && !(e.d.Plan.RunOnceEdges && s.Kind == "task" && startOnly(d)) {
					// A Task producer the planner judged alias-only may
					// still have been replaced (its claim was not
					// current); the consumer then follows the new one.
					if b.Steps[j].Kind == "task" {
						continue
					}
					return "", ErrInputs
				}
				ref = stable
			}
		}
		g.Dependencies = append(g.Dependencies, ref)
	}
	raw, err := json.Marshal(g)
	if err != nil || len(raw) > 64<<10 {
		return "", ErrInputs
	}
	return string(raw), nil
}

// Prepare freezes exact actor/epoch/request/key/CAS/value after dependencies
// have committed and met their distinct native gates. Persist the candidate
// BEFORE Send. A repeated prepare returns the original command unchanged.
// PrepareRefusal names Prepare's first bare ErrInputs check that key fails
// (the checks with their own codes report those), or "".
func (e Execution) PrepareRefusal(key string) string {
	switch {
	case e.index(key) < 0:
		return "NO_STAGE"
	case e.d.Closed:
		return "CLOSED"
	case e.d.Stopping:
		return "STOPPING"
	case e.d.Paused:
		return "PAUSED"
	case e.d.CompletedAt != 0:
		return "COMPLETED"
	case e.Lost(key):
		return "LISTENER_NODE_REMOVED"
	}
	return ""
}

func (e Execution) Prepare(c access.Catalog, expected uint64, key string, base state.Object, now uint64) (Execution, state.Command, error) {
	i := e.index(key)
	if i < 0 || expected != e.d.Revision || e.d.Closed || e.d.Stopping || e.d.Paused || e.d.CompletedAt != 0 || e.d.Stages[i].Lost != nil {
		return e, state.Command{}, ErrInputs
	}
	if err := e.authorize(c, i); err != nil {
		return e, state.Command{}, err
	}
	if old := e.d.Stages[i].Command; old != nil {
		return e, *old, nil
	}
	if !e.replacementAllows(i) {
		return e, state.Command{}, inputError(refusal.WavePending.Code, key)
	}
	baseRef, present := e.preparationBase(i)
	if base.Revision != baseRef.Revision || base.Generation != baseRef.Generation || base.Present != present {
		return e, state.Command{}, inputError(refusal.PlanBaseConflict.Code, key)
	}
	if !e.dependencies(i, now) {
		return e, state.Command{}, inputError(refusal.DependencyPending.Code, key)
	}
	value, err := e.commandValue(i)
	if err != nil {
		return e, state.Command{}, err
	}
	if r := e.d.Replacement; r != nil && (r.is(phaseRetiring) || r.is(phaseFetching) || r.is(phaseSurging) && !e.surgeTask(i) && !e.surgeNeed(i) && !r.closeWave()) && (!base.Present || base.Value != value) {
		return e, state.Command{}, inputError(refusal.WavePending.Code, key)
	}
	if e.replacementFutureNode(i) && !e.surgeNeed(i) && (!base.Present || base.Value != value) {
		return e, state.Command{}, inputError(refusal.WavePending.Code, key)
	}
	cmd := state.Command{Actor: e.d.Submitter, Epoch: e.d.Epoch, RequestID: requestID(e.d.Operation, key), Key: key, Value: value, Expected: base.Revision}
	// A surged target replaces a native that keeps running: its object gets
	// a new generation in place.
	cmd.Renew = present && e.surgeTarget(i)
	n, err := e.clone()
	if err != nil {
		return e, state.Command{}, err
	}
	n.d.Stages[i].Command = &cmd
	if e.d.Stages[i].Held() || e.d.Stages[i].Kept != nil {
		n.d.Stages[i].Kept = nil
		// The held stage's observation was the running original's. Once the
		// target has a command the stage is no longer held, so that fact
		// would name a target that is not Applied (OBSERVATION_STAGE_NOT_APPLIED)
		// and every later advance was refused. A surge target reaches here
		// with its original still running and observed; a closed wave already
		// dropped it (FinishRetirement).
		n.d.Stages[i].Observation = nil
	}
	if !cmd.Renew && base.Present && base.Value == value && base.Revision > 0 && base.Generation > 0 {
		n.d.Stages[i].Noop = true
		n.d.Stages[i].Result = &state.Result{Code: state.Applied, Index: base.Revision, Revision: base.Revision, Generation: base.Generation}
		return n, cmd, nil
	}
	j, err := reconcile.SetDesired(reconcile.State{}, reconcile.Desired{Revision: n.d.Revision, Resource: reconcile.Resource{Generation: n.d.Revision, Spec: string(goal(cmd)), Present: true}})
	if err != nil {
		return e, state.Command{}, err
	}
	j, _, err = reconcile.Plan(j)
	if err != nil {
		return e, state.Command{}, err
	}
	n.d.Stages[i].Journal = j
	return n, cmd, nil
}
func (e Execution) Send(c access.Catalog, expected uint64, key string, now uint64) (Execution, state.Command, error) {
	i := e.index(key)
	// A settling resend repeats a send already made, so it also goes out
	// while the deploy is stopping and without a first send's order.
	resend := i >= 0 && e.d.Stopping && e.d.Stages[i].StoppingResend()
	if i < 0 || expected != e.d.Revision || e.d.Closed || e.d.Paused || e.d.Stopping && !resend || e.d.CompletedAt != 0 || e.d.Stages[i].Command == nil || e.d.Stages[i].Noop || e.d.Stages[i].Result != nil || !resend && (!e.replacementAllows(i) || !e.dependencies(i, now)) {
		return e, state.Command{}, ErrInputs
	}
	if err := e.authorize(c, i); err != nil {
		return e, state.Command{}, err
	}
	old := e.d.Stages[i].Journal
	if old.Pending == nil {
		return e, state.Command{}, ErrInputs
	}
	if e.d.Stages[i].ReplayDue() {
		n, err := e.clone()
		if err != nil {
			return e, state.Command{}, err
		}
		// Keep the original pending ID, target and Unknown history: this is
		// the authorized second transmission of the same command, not a reset.
		n.d.Stages[i].Journal.Pending.Phase = reconcile.Dispatched
		n.d.Stages[i].Replay.Dispatched = true
		return n, *n.d.Stages[i].Command, nil
	}
	j, err := reconcile.Dispatch(old, old.Pending.ID)
	if err != nil {
		return e, state.Command{}, err
	}
	n, err := e.clone()
	if err != nil {
		return e, state.Command{}, err
	}
	n.d.Stages[i].Journal = j
	return n, *n.d.Stages[i].Command, nil
}

// UnknownStep is a stage whose command send is Unknown and may be resent.
type UnknownStep struct {
	Key     string
	Command [32]byte
	// Resent is true when an authorized resend is waiting to go out.
	Resent bool `json:",omitempty"`
}

// UnknownSteps lists the stages whose send is Unknown, in plan order.
func (e Execution) UnknownSteps() []UnknownStep {
	var out []UnknownStep
	for _, s := range e.d.Stages {
		if s.Command != nil && s.Result == nil && s.Journal.Pending != nil && s.Journal.Pending.Phase == reconcile.RecoveryRequired {
			out = append(out, UnknownStep{Key: s.Key, Command: state.Digest(*s.Command), Resent: s.ReplayDue()})
		}
	}
	return out
}

// ReplayDue reports whether an authorized replay is waiting to be sent.
func (s StageRecord) ReplayDue() bool {
	return s.Result == nil && s.Replay != nil && !s.Replay.Dispatched && s.Journal.Pending != nil && s.Journal.Pending.Phase == reconcile.RecoveryRequired
}

// Sendable reports whether the stage's command is waiting to be sent: first
// prepared, or an authorized replay.
func (s StageRecord) Sendable() bool {
	return s.Journal.Pending != nil && s.Journal.Pending.Phase == reconcile.Prepared || s.ReplayDue()
}

// AuthorizeReplay lets the exact command of a stage left Unknown be sent once
// more, on an explicit current management decision. The shared ledger
// deduplicates the command by its request ID, so if the first send did
// commit, the replay only finds that result; a late result is collected
// normally. It never asserts the first send was not applied.
func (e Execution) AuthorizeReplay(expected uint64, key, request string, digest [32]byte, shared state.State) (Execution, error) {
	return e.authorizeReplay(expected, key, request, digest, shared, false)
}

// AuthorizeSettlingReplay is AuthorizeReplay under app-deployment-takeover:
// the resend is also allowed while the app goes down, and once it went out and
// the stage has its result it no longer holds the execution open.
func (e Execution) AuthorizeSettlingReplay(expected uint64, key, request string, digest [32]byte, shared state.State) (Execution, error) {
	return e.authorizeReplay(expected, key, request, digest, shared, true)
}

func (e Execution) authorizeReplay(expected uint64, key, request string, digest [32]byte, shared state.State, settles bool) (Execution, error) {
	i := e.index(key)
	if i < 0 || expected != e.d.Revision || request == "" || len(request) > 512 || e.d.Closed || e.d.Stopping && !settles || e.d.Paused {
		return e, ErrInputs
	}
	s := e.d.Stages[i]
	if s.Command == nil || s.Noop || s.Result != nil || s.Journal.Pending == nil || s.Journal.Pending.Phase != reconcile.RecoveryRequired || state.Digest(*s.Command) != digest || s.Replay != nil && (!s.Replay.Dispatched || s.Replay.Request == request) {
		return e, ErrInputs
	}
	epoch, retained := shared.LedgerEpoch(s.Command.Actor)
	if !retained || epoch != s.Command.Epoch || shared.ModuleExpired(*s.Command) {
		return e, inputError("ORIGINAL_COMMAND_EXPIRED", key)
	}
	if _, found := shared.LookupResult(*s.Command); found {
		return e, ErrInputs
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Stages[i].Replay = &MutationReplay{Request: request, Revision: expected, Settles: settles}
	return n, nil
}

// StoppingResend reports whether the stage's resend may go out while the app
// goes down.
func (s StageRecord) StoppingResend() bool { return s.ReplayDue() && s.Replay.Settles }

// openSend reports a stage whose command is sent or waiting to be sent: a
// pending journal entry, a resend that still holds it, or a command without a
// result.
func (s StageRecord) openSend() bool {
	return s.Journal.Pending != nil || s.Replay != nil && !(s.Replay.Settles && s.Replay.Dispatched) || s.Command != nil && !s.Noop && s.Result == nil
}

func (e Execution) Unknown(expected uint64, key string) (Execution, error) {
	i := e.index(key)
	if i < 0 || expected != e.d.Revision {
		return e, ErrInputs
	}
	old := e.d.Stages[i].Journal
	if old.Pending == nil {
		return e, ErrInputs
	}
	j, err := reconcile.Settle(old, old.Pending.ID, reconcile.EffectUnknown)
	if err != nil {
		return e, err
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Stages[i].Journal = j
	return n, nil
}

// Commit consumes an authenticated authoritative result/lookup of the EXACT
// original request. An absent lookup is not an input to this function and does
// not clear Unknown. Current user revocation does not erase an original result.
func (e Execution) Commit(expected uint64, key string, original state.Command, result state.Result) (Execution, error) {
	i := e.index(key)
	if i < 0 || expected != e.d.Revision || e.d.Stages[i].Command == nil || *e.d.Stages[i].Command != original || !validResult(result) {
		return e, ErrInputs
	}
	s := e.d.Stages[i]
	if s.Result != nil {
		if *s.Result == result {
			return e, nil
		}
		return e, ErrInputs
	}
	if s.Journal.Pending == nil {
		return e, ErrInputs
	}
	outcome := reconcile.EffectNotApplied
	if result.Code == state.Applied {
		outcome = reconcile.EffectApplied
	}
	j, err := reconcile.Settle(s.Journal, s.Journal.Pending.ID, outcome)
	if err != nil {
		return e, err
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Stages[i].Journal = j
	n.d.Stages[i].Result = &result
	return n, nil
}

type Observation struct {
	IngressBackends                                     []ObjectRef            `json:",omitempty"`
	IngressDrained                                      []ObjectRef            `json:",omitempty"`
	TaskFact                                            *containerops.TaskFact `json:",omitempty"`
	LogDriver                                           string                 `json:",omitempty"`
	Cluster                                             [32]byte
	Plan                                                [32]byte
	Operation, Key, Native                              string
	Owner                                               [32]byte
	Command                                             [32]byte
	Generation, Revision, Sequence, At                  uint64
	Applied, Healthy, Released, Stopped, Gone, Retained bool
	Pins                                                uint64
	Signature                                           []byte
	Exit                                                *engine.ContainerExit `json:",omitempty"`
	StartedAt                                           int64                 `json:",omitempty"`
	// Expired is set only by the reducer when the owner stopped renewing
	// this observation. It is not signed and clears with the next fact.
	Expired   bool            `json:",omitempty"`
	Restart   *TaskRestart    `json:",omitempty"`
	OwnerBoot string          `json:",omitempty"`
	AppChecks *AppCheckResult `json:",omitempty"`
	// Failure is a signed permanent Task preparation failure (task_failure.go).
	Failure string `json:",omitempty"`
	// Facts marks the fact-only form of an execution begun under
	// AppObservationFactsV1: AppChecks.ValidUntil and TaskFact.LastCheck.At
	// are zero, so a renewal never differs from the stored fact. It is part of
	// the signed bytes.
	Facts bool `json:",omitempty"`
}

func successfulCompletion(o Observation) bool {
	return o.Applied && !o.Released && o.Exit != nil && o.Exit.Valid() && o.Exit.Code == 0
}

func appliedObservation(o Observation) bool {
	return o.Applied && (o.Exit == nil || o.Exit.Valid() && o.Exit.Code == 0)
}

func validExitObservation(step Step, o Observation) bool {
	return o.Exit == nil || step.Kind == "task" && o.Applied && !o.Healthy && !o.Released && !o.Stopped && !o.Gone && !o.Retained && o.Exit.Valid() && uint64(o.Exit.FinishedAt/1_000_000_000) <= o.At
}

// ObservationRenews reports whether o only renews old: the same owner facts
// with a later sequence and a time no earlier.
func ObservationRenews(old, o Observation) bool {
	if o.Sequence <= old.Sequence || o.At < old.At {
		return false
	}
	old.Sequence, old.At, old.Signature = 0, 0, nil
	o.Sequence, o.At, o.Signature = 0, 0, nil
	return bytes.Equal(goal(old), goal(o))
}

func ObservationBytes(o Observation) []byte {
	o.Signature, o.Expired = nil, false
	raw, _ := json.Marshal(o)
	return append([]byte("sfc-app-observation-1\x00"), raw...)
}
func (e Execution) validObservation(i int, o Observation) bool {
	return e.validObservationForPlan(i, o, e.PlanID())
}

// planDigest belongs to the exact plan already validated by the caller in
// this same call; it is neither a cached authority nor an observation shortcut.
func (e Execution) validObservationForPlan(i int, o Observation, planDigest [32]byte) bool {
	return e.observationRefusal(i, o, planDigest) == ""
}

// observationRefusal names the first check o fails, or "" when o is a valid
// owner fact for stage i. It is the one source of validObservationForPlan, so
// ObserveRefusal can name a refusal without a second copy of the rules.
func (e Execution) observationRefusal(i int, o Observation, planDigest [32]byte) string {
	s := e.d.Stages[i]
	step := e.observationStep(i)
	if !e.validIngressBackends(i, o) {
		return "INGRESS_BACKENDS"
	}
	if original := s.source(); original != nil {
		if o.AppChecks != nil || o.Released || original.Native != "" && o.Native != original.Native {
			return "HELD_STAGE"
		}
		s.Command, s.Result = &original.Command, &original.Result
	}
	if o.Facts != e.d.Facts {
		return "OBSERVATION_FORM"
	}
	if o.Facts && (o.AppChecks != nil && o.AppChecks.ValidUntil != 0 || o.TaskFact != nil && o.TaskFact.LastCheck != nil && o.TaskFact.LastCheck.At != 0) {
		return "OBSERVATION_CLOCK"
	}
	if o.TaskFact != nil && (step.Kind != "task" || !o.TaskFact.ValidForm(o.At, o.Facts) || o.TaskFact.State == "running" && (!o.Applied || o.Stopped || o.Gone || o.Exit != nil) || o.TaskFact.State != "running" && o.Healthy || o.Exit != nil && o.TaskFact.State != "exited") {
		return "TASK_FACT"
	}
	if !containerops.ValidLogDriver(o.LogDriver) || o.LogDriver != "" && step.Kind != "task" {
		return "LOG_DRIVER"
	}
	if !e.validTaskInstance(i, o) {
		return "TASK_INSTANCE"
	}
	if !e.validFailureObservation(i, o) {
		return "FAILURE"
	}
	if e.d.Stages[i].source() == nil && !e.validAppChecks(i, o) {
		return "APP_CHECKS"
	}
	switch {
	case step.Owner == ([32]byte{}) || s.Command == nil || s.Result == nil || s.Result.Code != state.Applied:
		return "STAGE_NOT_APPLIED"
	case o.Cluster != e.d.Plan.Cluster || o.Plan != planDigest || o.Operation != e.d.Operation:
		return "PLAN_OR_OPERATION"
	case o.Key != s.Key || o.Native == "" || len(o.Native) > 256 || strings.ContainsAny(o.Native, "\x00\r\n"):
		return "KEY_OR_NATIVE"
	case o.Owner != step.Owner:
		return "OWNER"
	case o.Command != state.Digest(*s.Command) || o.Generation != s.Result.Generation || o.Revision != s.Result.Revision:
		return "COMMAND_GENERATION"
	case o.Sequence == 0 || o.At == 0 || o.Healthy && !o.Applied:
		return "FIELDS"
	case !validExitObservation(step, o):
		return "EXIT"
	case o.Released && !(o.Stopped && o.Pins == 0 && (step.Retain && o.Retained && !o.Gone || !step.Retain && o.Gone && !o.Retained)):
		return "RELEASE"
	case !ed25519.Verify(ed25519.PublicKey(o.Owner[:]), ObservationBytes(o), o.Signature):
		return "SIGNATURE"
	}
	return ""
}

func (e Execution) Observe(expected uint64, o Observation, now uint64) (Execution, error) {
	why, err := e.observeRefusal(expected, o, now)
	if err != nil {
		return e, err
	}
	if why == "SAME" {
		return e, nil
	}
	i := e.index(o.Key)
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	o.Signature = bytes.Clone(o.Signature)
	if o.Exit != nil {
		exit := *o.Exit
		o.Exit = &exit
	}
	if o.Restart != nil {
		proof := o.Restart.Clone()
		o.Restart = &proof
	}
	if o.AppChecks != nil {
		copy := *o.AppChecks
		o.AppChecks = &copy
	}
	n.d.Stages[i].Observation = &o
	return n, nil
}

// ObserveRefusal names why Observe refuses o, or "" when it accepts it (or
// o repeats the stored fact). Result codes carry no reason, so an owner whose
// observe keeps failing replays this on its local view to log the check.
func (e Execution) ObserveRefusal(expected uint64, o Observation, now uint64) string {
	why, err := e.observeRefusal(expected, o, now)
	if err == nil {
		return ""
	}
	return why
}

// observeRefusal is Observe's checks: a named reason with the error Observe
// returns, or "SAME" with a nil error when o repeats the stored fact.
func (e Execution) observeRefusal(expected uint64, o Observation, now uint64) (string, error) {
	i := e.index(o.Key)
	switch {
	case i < 0:
		return "NO_STAGE", ErrInputs
	case expected != e.d.Revision:
		return "REVISION", ErrInputs
	case o.At > now:
		return "AHEAD_OF_REPORT", ErrInputs
	case o.Expired:
		return "EXPIRED_FLAG", ErrInputs
	}
	if why := e.observationRefusal(i, o, e.PlanID()); why != "" {
		return why, ErrInputs
	}
	if o.Applied && e.d.Stages[i].source() == nil && !e.activationReady(i) {
		return "ACTIVATION_PENDING", inputError(refusal.ActivationPending.Code, o.Key)
	}
	if o.Released && !e.CanRelease(o.Key) {
		return "LIFETIME_PENDING", inputError("LIFETIME_PENDING", o.Key)
	}
	old := e.d.Stages[i].Observation
	if old == nil {
		return "", nil
	}
	if o.Sequence == old.Sequence {
		if bytes.Equal(goal(o), goal(*old)) {
			return "SAME", nil
		}
		return "SEQUENCE_REUSED", ErrInputs
	}
	switch {
	case o.Sequence < old.Sequence:
		return "SEQUENCE_BEHIND", ErrInputs
	case o.At < old.At:
		return "TIME_BEHIND", ErrInputs
	case o.Native != old.Native:
		return "NATIVE_CHANGED", ErrInputs
	case old.Released && !o.Released:
		return "RELEASED_BEFORE", ErrInputs
	case !o.Released && !validInstanceTransition(*old, o):
		return "INSTANCE_TRANSITION", ErrInputs
	case !o.Released && old.LogDriver != "" && o.LogDriver != old.LogDriver:
		// Docker's logger is fixed when this native container is created.
		// Old peers may omit it; once observed it cannot become a different
		// driver on the same native lifetime. Closure may omit live metadata.
		return "LOG_DRIVER_CHANGED", ErrInputs
	case !validExitTransition(*old, o):
		return "EXIT_TRANSITION", ErrInputs
	case !validFailureTransition(*old, o):
		return "FAILURE_TRANSITION", ErrInputs
	}
	return "", nil
}

// CheckRenewal reports whether o, sent over SFCP instead of Raft, only
// renews key's stored observation: same signed facts, later sequence, not
// expired. A renewal never changes the Execution.
func (e Execution) CheckRenewal(o Observation, now uint64) error {
	i := e.index(o.Key)
	if i < 0 || o.At > now || o.Expired || !e.validObservation(i, o) {
		return ErrInputs
	}
	old := e.d.Stages[i].Observation
	if old == nil || old.Expired || !ObservationRenews(*old, o) {
		return ErrInputs
	}
	return nil
}

// ExpireObservation marks key's observation Expired once its owner stopped
// renewing it for maxAge. sequence names the observation the leader found
// stale, so a newer fact is never expired. It is one Raft write per outage.
func (e Execution) ExpireObservation(expected uint64, key string, sequence, now, maxAge uint64) (Execution, error) {
	i := e.index(key)
	if i < 0 || expected != e.d.Revision || maxAge == 0 {
		return e, ErrInputs
	}
	o := e.d.Stages[i].Observation
	if o == nil || o.Expired || o.Sequence != sequence || o.At > now || now-o.At <= maxAge {
		return e, ErrInputs
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	expired := *n.d.Stages[i].Observation
	expired.Expired = true
	n.d.Stages[i].Observation = &expired
	return n, nil
}

func (e Execution) Pause(c access.Catalog, actor string, expected uint64, paused bool) (Execution, error) {
	if expected != e.d.Revision || e.d.Stopping || e.d.Closed || e.d.CompletedAt != 0 || c.Authorize(actor, e.d.Plan.Tenant, access.Deploy, "") != nil {
		return e, ErrInputs
	}
	if e.d.Paused == paused {
		return e, nil
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Paused = paused
	return n, nil
}
func (e Execution) Finish(expected, now uint64) (Execution, error) {
	if e.d.Replacement != nil && !e.d.Replacement.is(phaseComplete) {
		return e, inputError(refusal.WavePending.Code, "finish")
	}
	if expected != e.d.Revision || now == 0 || e.d.Stopping || e.d.Closed || e.d.Paused {
		return e, ErrInputs
	}
	if e.d.CompletedAt != 0 {
		return e, nil
	}
	for i, step := range e.d.Plan.Steps {
		if !e.satisfies(i, step.Completion, now) {
			return e, ErrInputs
		}
	}
	if e.appChecksStatus(now) != contract.Pass {
		return e, ErrInputs
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.CompletedAt = now
	for i, step := range n.d.Plan.Steps {
		if step.Completion != Committed && n.d.Stages[i].Lost == nil {
			if n.d.Stages[i].Observation == nil {
				return e, ErrInputs
			}
			o := *n.d.Stages[i].Observation
			o.Signature = bytes.Clone(o.Signature)
			n.d.CompletionWitness = append(n.d.CompletionWitness, o)
		}
	}
	return n, nil
}

// Stop prevents new dispatch and safely aborts only Prepared A2 calls. Already
// dispatched/unknown calls keep their original operation and references until
// authoritative settlement. It does not rewind Desired or delete native data.
func (e Execution) Stop(c access.Catalog, actor string, expected uint64) (Execution, error) {
	return e.stop(expected, c.AuthorizeCleanup(actor, e.d.Plan.Tenant, access.Deploy) == nil)
}

func (e Execution) stop(expected uint64, authorized bool) (Execution, error) {
	if expected != e.d.Revision || e.d.Closed || !authorized {
		return e, ErrInputs
	}
	if e.d.Stopping {
		return e, nil
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Stopping = true
	for i, s := range n.d.Stages {
		// A stopping deploy keeps no listener: the retirement drains it by
		// its claim, and its report would name backends that are going away.
		if s.Kept != nil {
			n.d.Stages[i].Kept, n.d.Stages[i].Observation = nil, nil
		}
		if s.Command != nil && !s.Noop {
			j := reconcile.Stop(s.Journal)
			if j.Pending != nil && j.Pending.Phase == reconcile.Prepared {
				j, err = reconcile.AbortPrepared(j, j.Pending.ID)
				if err != nil {
					return e, err
				}
			}
			n.d.Stages[i].Journal = j
		}
	}
	return n, nil
}
func (e Execution) CanRelease(key string) bool {
	i := e.index(key)
	if i < 0 || !e.d.Stopping || e.d.Stages[i].Journal.Pending != nil {
		return false
	}
	for j, step := range e.d.Plan.Steps {
		if slices.ContainsFunc(step.Dependencies, func(d Dependency) bool { return d.Key == key && !slices.Contains(step.Identity, d.Key) }) || slices.ContainsFunc(step.Activation, func(d Dependency) bool { return d.Key == key }) {
			s := e.d.Stages[j]
			if s.Journal.Pending != nil || s.Lost == nil && s.Result != nil && s.Result.Code == state.Applied && step.Node != "" && (s.Observation == nil || !s.Observation.Released) {
				return false
			}
		}
	}
	return true
}
func (e Execution) Close(expected uint64) (Execution, error) {
	if expected != e.d.Revision || !e.d.Stopping {
		return e, ErrInputs
	}
	if e.d.Closed {
		return e, nil
	}
	for i, s := range e.d.Stages {
		if s.Journal.Pending != nil || s.Lost == nil && s.Result != nil && s.Result.Code == state.Applied && e.d.Plan.Steps[i].Node != "" && (s.Observation == nil || !s.Observation.Released) {
			return e, ErrInputs
		}
	}
	n, err := e.clone()
	if err != nil {
		return e, err
	}
	n.d.Closed = true
	return n, nil
}

// Paused reports whether a person paused the deploy.
func (e Execution) Paused() bool { return e.d.Paused }

func (e Execution) Status() string {
	if e.d.Closed {
		return "Closed"
	}
	if e.d.Stopping {
		return "Stopping"
	}
	if e.d.CompletedAt != 0 {
		return "Succeeded"
	}
	any, all := false, true
	for _, s := range e.d.Stages {
		if stageFailed(s) {
			return "Failed"
		}
		if s.Journal.Pending != nil && s.Journal.Pending.Phase == reconcile.RecoveryRequired {
			return "Unknown"
		}
		any = any || s.Command != nil
		all = all && (s.Result != nil || s.Lost != nil)
	}
	if e.d.Paused {
		return "Paused"
	}
	if all {
		return "Verifying"
	}
	if any {
		return "Applying"
	}
	return "Planned"
}

func validResult(r state.Result) bool {
	if !r.ValidReason() || r.Index == 0 || r.Generation > r.Revision {
		return false
	}
	return r.Code != state.Applied || r.Revision == r.Index && r.Generation > 0
}

// Health is current owner evidence; it is independent of the immutable fact
// that an operation previously completed its required verification.
func (e Execution) Health(now uint64) string {
	health, _ := e.HealthWithReason(now)
	return health
}

// HealthWithReason is Health and, unless Healthy, the first cause found, for
// status display only.
func (e Execution) HealthWithReason(now uint64) (string, *HealthReason) {
	health, reason := e.healthWithReason(now)
	if health != "Healthy" && !e.d.Closed {
		// A step that failed is what ended the deploy: it goes before any
		// other cause, such as a listener whose backends are not all ready.
		if failed := e.failedStageReason(); failed != nil {
			return health, failed
		}
	}
	return health, reason
}

func (e Execution) healthWithReason(now uint64) (string, *HealthReason) {
	if e.d.Closed {
		return "Unknown", nil
	}
	if i, ok := e.partialReplicaIndex(now); ok {
		return "Degraded", e.stageReason(HealthReplicasPartial, i)
	}
	for index, step := range e.d.Plan.Steps {
		if step.Kind == "ingress" && len(step.Identity) != 0 {
			o := e.d.Stages[index].Observation
			if o != nil && o.AvailableAt(now) && !e.ingressAllReady(index, *o) {
				return "Degraded", e.stageReason(HealthIngressNotReady, index)
			}
		}
	}
	if e.d.Replacement != nil {
		// A still-pending later node cannot hide a known first-wave failure.
		// Held facts describe the original native, never target completion.
		for i, stage := range e.d.Stages {
			step, observation := e.observationStep(i), stage.Observation
			if step.Kind == "task" && observation != nil && observation.Live(now) {
				if code := observationProblem(step, *observation, false); code != "" {
					return "Degraded", e.observationReason(code, i, *observation)
				}
			}
		}
	}
	for i, step := range e.d.Plan.Steps {
		if step.Node == "" {
			continue
		}
		s := e.d.Stages[i]
		switch {
		case s.Result == nil:
			return "Unknown", e.stageReason(HealthStepPending, i)
		case s.Result.Code != state.Applied:
			return "Unknown", e.stageReason(HealthStepRejected, i)
		case s.Observation == nil || !s.Observation.Live(now):
			return "Unknown", e.stageReason(HealthNotObserved, i)
		}
		if code := observationProblem(step, *s.Observation, true); code != "" {
			return "Degraded", e.observationReason(code, i, *s.Observation)
		}
	}
	switch e.appChecksStatus(now) {
	case contract.Pass:
		return "Healthy", nil
	case contract.Fail:
		return "Degraded", &HealthReason{Code: HealthAppCheckFailed}
	default:
		return "Unknown", &HealthReason{Code: HealthAppCheckPending}
	}
}

// AvailableAt is serving evidence only. Callers separately validate the owner
// signature, current object/ref and node eligibility; it proves no new effect.
// Live reports whether o's owner still renews it at now. Owners renew an
// unchanged observation over SFCP, not Raft; the leader marks it Expired
// in Raft once renewals stop for AppObservationMaxAge. Age is never read
// from the stored At, which only moves when a fact changes.
func (o Observation) Live(now uint64) bool { return !o.Expired && o.At <= now }

func (o Observation) AvailableAt(now uint64) bool {
	return o.At != 0 && o.Live(now) && o.Applied && o.Healthy && !o.Released && !o.Stopped && !o.Gone && o.Exit == nil
}

// partialReplicaIndex is the first unavailable stage of a service whose
// other replicas still serve.
func (e Execution) partialReplicaIndex(now uint64) (int, bool) {
	type counts struct {
		total, available int
		down             []int
	}
	services := map[string]counts{}
	for i, step := range e.d.Plan.Steps {
		if step.Kind != "task" {
			continue
		}
		var service ComposeService
		if json.Unmarshal(step.Goal, &service) != nil || service.Sfc.Instance == nil {
			continue
		}
		count := services[service.Sfc.Instance.Service]
		count.total++
		stage := e.d.Stages[i]
		observation := stage.Observation
		if observation == nil && stage.Held() {
			observation = stage.Previous.Observation
		}
		if observation != nil && observation.AvailableAt(now) {
			count.available++
		} else {
			count.down = append(count.down, i)
		}
		services[service.Sfc.Instance.Service] = count
	}
	first := -1
	for _, count := range services {
		if count.available > 0 && count.available < count.total && (first < 0 || count.down[0] < first) {
			first = count.down[0]
		}
	}
	return first, first >= 0
}

// ActivationReady separates an exact committed Task intent from permission to
// create/start its native process. Adapters still check current policy and
// acquire the original native dependencies at their actual effect boundary.
func (e Execution) ActivationReady(key string) bool {
	i := e.index(key)
	if i >= 0 && !e.d.Stopping && !e.d.Closed {
		if old, held := e.heldExecution(key); held {
			return old.ActivationReady(key)
		}
	}
	if i < 0 || e.d.Paused || e.d.Stopping || e.d.Closed || e.d.Stages[i].Result == nil || e.d.Stages[i].Result.Code != state.Applied {
		return false
	}
	return e.activationReady(i)
}

func (e Execution) activationReady(i int) bool {
	for _, d := range e.d.Plan.Steps[i].Activation {
		j := e.index(d.Key)
		if j < 0 {
			return false
		}
		stage := e.d.Stages[j]
		if stage.Result == nil || stage.Result.Code != state.Applied || stage.Observation == nil || !stage.Observation.Applied || stage.Observation.Released {
			return false
		}
		if e.d.Plan.Steps[j].Kind == "inputs" {
			var g GoalCommand
			if stage.Command == nil || json.Unmarshal([]byte(stage.Command.Value), &g) != nil || e.d.Stages[i].Result == nil {
				return false
			}
			result := e.d.Stages[i].Result
			// The inputs were made for this generation; a same-generation
			// update of the Task (aliases) keeps them (Step.Stable).
			if !slices.ContainsFunc(g.Dependencies, func(ref ObjectRef) bool {
				return ref.Key == e.d.Stages[i].Key && ref.Generation == result.Generation && ref.Revision <= result.Revision
			}) {
				return false
			}
		}
	}
	return true
}
func (e Execution) Inputs(service, consumer string, requester [32]byte) (Needs, error) {
	key := ResourceKey("task", e.d.Plan.Tenant, e.d.Plan.App, service)
	i := e.index(key)
	if i < 0 || e.d.Stages[i].Result == nil || e.d.Stages[i].Result.Code != state.Applied {
		return Needs{}, inputError("TASK_GENERATION_PENDING", key)
	}
	return (Blueprint{e.d.Plan}).Inputs(service, consumer, e.d.Stages[i].Result.Generation, requester)
}
