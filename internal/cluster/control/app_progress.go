// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

const AppObservationMaxAge uint64 = 30

// AppObservationLinkedMaxAge replaces AppObservationMaxAge while the owner
// has stayed connected to the leader since its last fact or renewal: the
// owner reports a changed fact at once, so a renewal only has to prove its
// loop is still running.
const AppObservationLinkedMaxAge uint64 = 300

// CheckAppBinding uses the actual immutable reducer before a member proposes a
// reservation. Missing approval/quota is a waiting condition, not a reason to
// create an endless stream of denied Raft entries. The FSM still rechecks the
// signed command and current CAS when the proposal is actually committed.
func (p Policy) CheckAppBinding(s state.State, r AppProgress) error {
	if r.Action != "bind-inputs" {
		return ErrCatalog
	}
	root := s.Object(AppsKey).Revision
	if r.RootRevision > root || r.Epoch != s.ModuleEpoch() {
		return fmt.Errorf("binding view changed: apps root %d/%d epoch %d/%d: %w", r.RootRevision, s.Object(AppsKey).Revision, r.Epoch, s.ModuleEpoch(), ErrCatalog)
	}
	cmd, err := r.Command()
	if err != nil {
		return err
	}
	if _, code := p.reduceAppProgress(s, cmd); code != state.Applied {
		return fmt.Errorf("binding reservation reducer rejected code=%d: %w", code, ErrCatalog)
	}
	return nil
}

// CheckObservationRenewal admits an owner's renewal of an unchanged
// observation. The leader keeps renewals in memory; they never reach Raft.
// It returns the stored observation's sequence the renewal extends.
func (p Policy) CheckObservationRenewal(s state.State, r AppProgress, now uint64) (uint64, error) {
	if r.Action != "observe" || r.Observation == nil || r.Observation.Key != r.Key {
		return 0, fmt.Errorf("%w: not an observe report of the stage key", ErrCatalog)
	}
	cmd, err := r.Command()
	if err != nil {
		return 0, err
	}
	if r, err = p.appProgress(s, cmd); err != nil {
		return 0, err
	}
	a, err := p.readOnlyApps(s)
	if err != nil {
		return 0, err
	}
	entry, ok := a.lookup(appKey(r.Tenant, r.App))
	if !ok {
		return 0, fmt.Errorf("%w: the app is not in the book", ErrCatalog)
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.ActiveOperation() != r.Operation {
		return 0, fmt.Errorf("%w: the report's operation is not the active one", ErrCatalog)
	}
	if err := e.CheckRenewal(*r.Observation, now); err != nil {
		return 0, fmt.Errorf("%w: the stored observation does not renew (%v)", ErrCatalog, err)
	}
	stage, _ := e.Stage(r.Key)
	return stage.Observation.Sequence, nil
}

// AppProgress is an installed member's signed transition request. It contains
// no supplied commit result or replacement execution. Every transition consumes
// the original Execution/Inventory and the same authoritative A1 ledger.
type AppProgress struct {
	Type                                string `json:",omitempty"` // reportType, stamped by the leader (R18 S8)
	Schema                              uint8
	Cluster, Reporter                   [32]byte
	Tenant, App, Operation, Key, Action string
	Expected, At                        uint64
	Observation                         *deployment.Observation `json:",omitempty"`
	Epoch                               uint64
	RequestID                           string
	RootRevision                        uint64
	Signature                           []byte
	Release                             *AppBindingRelease   `json:",omitempty"`
	Volume                              *volumes.NativeReady `json:",omitempty"`
	// Refused is a collect report's refusal code of the stage's command, as
	// the server answered the owner that sent it.
	Refused *state.Code            `json:",omitempty"`
	Retire  *AppRetirementProgress `json:",omitempty"`
	// ExpireSequence names the observation an expire-observation report
	// marks Expired: the leader stopped receiving its owner's renewals.
	ExpireSequence uint64 `json:",omitempty"`
	// Stage is the digest of the stage record a stage report was planned
	// against (Execution.StageDigest). Stage reports are checked against it,
	// not against the whole app revision, so progress on other stages and
	// unrelated app changes do not reject them.
	Stage string `json:",omitempty"`
	// Images are a resolve-images report's tag resolutions: the deploy's
	// tags, once, before its tasks are prepared (Execution.ResolveImages).
	Images []deployment.ImageResolution `json:",omitempty"`
	// IngressShared is set by a resolve-images report of a cluster with
	// buildinfo.AppIngressSharedRuntimeV1: the re-plan of a held deploy
	// gives the verdict the begin-app entry gave.
	IngressShared bool `json:",omitempty"`
	// HoldPlan is set by a resolve-images report of a cluster with
	// buildinfo.AppTagHoldPlanV1.
	HoldPlan bool `json:",omitempty"`
	// FailedBase is set by a resolve-images report of a cluster with
	// buildinfo.AppFailedBaseV1.
	FailedBase bool `json:",omitempty"`
	// RouteSet is set by a resolve-images report of a cluster with
	// buildinfo.AppIngressRouteSetV1, like IngressShared.
	RouteSet bool `json:",omitempty"`
	// LineClose is set by a resolve-images report of a cluster with
	// buildinfo.AppIngressLineCloseV1, like IngressShared.
	LineClose bool `json:",omitempty"`
	// BindingNeeds is set by a resolve-images report of a cluster with
	// buildinfo.AppBindingNeedsV1, like IngressShared.
	BindingNeeds bool `json:",omitempty"`
	// GatewayConsumers is set by every report of a cluster with
	// buildinfo.AppGatewayConsumerV1; the entry then carries the feature.
	GatewayConsumers bool `json:",omitempty"`
	// FollowedAbsent is set by every report of a cluster with
	// buildinfo.AppFollowedAbsentV1; the entry then carries the feature.
	FollowedAbsent bool `json:",omitempty"`
	// InputsCarry is set by every report of a cluster with
	// buildinfo.AppInputsCarryV1; the entry then carries the feature.
	InputsCarry bool `json:",omitempty"`
	// Abandoned is the body of an abandoned-gone report.
	Abandoned *AppAbandonedGone `json:",omitempty"`
}

// AppAbandonedGone is the owner's signature that the native of a generation
// a takeover left behind is gone (deployment.AbandonedGeneration).
type AppAbandonedGone struct {
	Generation uint64
	Gone       []byte
}

func (AppProgress) reportType() string { return "app-progress" }

// StageDigest is the digest a member puts in a stage report planned on s.
func (p Policy) StageDigest(s state.State, tenant, app, key string) string {
	a, err := p.readOnlyApps(s)
	if err != nil {
		return ""
	}
	e, ok := a.Execution(tenant, app)
	if !ok {
		return ""
	}
	return e.StageDigest(key)
}

// StageReport reports whether action changes one stage record only. Its CAS
// is that stage's digest; any other action needs the exact app revision.
func StageReport(action string) bool {
	switch action {
	case "prepare", "send", "unknown", "replay", "collect", "bind-inputs", "release-inputs", "settle-socket", "volume-ready", "project-dns", "expire-observation":
		return true
	}
	return false
}

func AppProgressBytes(r AppProgress) []byte {
	r.Type = r.reportType()
	r.Signature = nil
	b, _ := json.Marshal(r)
	return append([]byte("sfc-app-progress-1\x00"), b...)
}
func (r AppProgress) Command() (state.Command, error) {
	r.Type = r.reportType()
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, RequestID: r.RequestID, Key: AppsKey, Expected: r.RootRevision, Value: string(raw)}
	// An observation is an immutable owner fact; every other transition is
	// bound to the exact app inventory revision it was planned against.
	if r.Action == "observe" {
		cmd.Target = state.AppObservationTarget
	} else {
		if r.RootRevision == 0 {
			return state.Command{}, ErrCatalog
		}
		cmd.Target = state.AppInventoryTarget
	}
	if r.Release != nil && r.Release.Carried {
		// Every server must close a carried source the same way.
		cmd.Features, _ = buildinfo.NewFeatures(buildinfo.AppCarriedReleaseV1)
	}
	if r.IngressShared {
		cmd.Features, _ = buildinfo.NewFeatures(buildinfo.AppIngressSharedRuntimeV1)
	}
	if r.HoldPlan {
		list := append(cmd.Features.List(), buildinfo.AppTagHoldPlanV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.FailedBase {
		list := append(cmd.Features.List(), buildinfo.AppFailedBaseV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.RouteSet {
		list := append(cmd.Features.List(), buildinfo.AppIngressRouteSetV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.LineClose {
		list := append(cmd.Features.List(), buildinfo.AppIngressLineCloseV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.GatewayConsumers {
		// The sender stamps it only when every member has the feature; the
		// first applied entry carrying it records it in the state.
		list := append(cmd.Features.List(), buildinfo.AppGatewayConsumerV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.FollowedAbsent {
		list := append(cmd.Features.List(), buildinfo.AppFollowedAbsentV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.BindingNeeds {
		list := append(cmd.Features.List(), buildinfo.AppBindingNeedsV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.InputsCarry {
		list := append(cmd.Features.List(), buildinfo.AppInputsCarryV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	if r.Abandoned != nil {
		list := append(cmd.Features.List(), buildinfo.AppDeploymentTakeoverV1)
		cmd.Features, _ = buildinfo.NewFeatures(list...)
	}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}
func (p Policy) appProgress(s state.State, cmd state.Command) (AppProgress, error) {
	var r AppProgress
	if cmd.Kind != state.ModuleReport || cmd.Key != AppsKey || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Reporter == ([32]byte{}) || r.At == 0 || r.At > math.MaxInt64 || r.Epoch != s.ModuleEpoch() || r.Expected == 0 || r.Tenant == "" || r.App == "" || r.Operation == "" || !ed25519.Verify(ed25519.PublicKey(r.Reporter[:]), AppProgressBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	original, err := r.Command()
	if err != nil || original != cmd {
		return r, ErrCatalog
	}
	members, err := p.Members(s)
	if err != nil || !members.MemberKey(r.Reporter) || r.Action == "advance-wave" && !members.WorkKey(r.Reporter) {
		return r, ErrCatalog
	}

	if isRetirementAction(r.Action) {
		if !validRetirementReport(r) {
			return r, ErrCatalog
		}
		return r, nil
	}
	if r.Observation != nil && r.Observation.Restart != nil && r.Observation.Restart.User != nil {
		a, err := p.readOnlyApps(s)
		if err != nil || !validUserRestart(a.entry(appKey(r.Tenant, r.App)), *r.Observation) {
			return r, ErrCatalog
		}
	}
	if r.Abandoned != nil && r.Action != "abandoned-gone" || r.Retire != nil || r.ExpireSequence != 0 && r.Action != "expire-observation" || r.Images != nil && r.Action != "resolve-images" || r.IngressShared && r.Action != "resolve-images" || r.BindingNeeds && r.Action != "resolve-images" || r.RouteSet && r.Action != "resolve-images" {
		return r, ErrCatalog
	}
	// A Task a deploy removed has no stage any more: its binding is released
	// against the app's revision.
	stageless := r.Action == "release-inputs" && r.Stage == ""
	if !stageless && StageReport(r.Action) != (len(r.Stage) == 64) || r.Stage != strings.ToLower(r.Stage) {
		return r, ErrCatalog
	}
	if r.Stage != "" {
		if _, err := hex.DecodeString(r.Stage); err != nil {
			return r, ErrCatalog
		}
	}
	if r.Refused != nil && (r.Action != "collect" && r.Action != "retire-collect" || *r.Refused == state.Applied) {
		return r, ErrCatalog
	}
	switch r.Action {
	case "prepare", "send", "unknown", "replay", "collect", "bind-inputs", "project-dns":
		if r.Key == "" || r.Observation != nil || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "observe":
		if r.Observation == nil || r.Observation.Key != r.Key || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "abandoned-gone":
		if r.Key == "" || r.Abandoned == nil || r.Abandoned.Generation == 0 || r.Observation != nil || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "finish", "advance-wave":
		if r.Key != "" || r.Observation != nil || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "resolve-images":
		if r.Key != "" || len(r.Images) == 0 || r.Observation != nil || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "expire-observation":
		if r.Key == "" || r.ExpireSequence == 0 || r.Observation != nil || r.Release != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "release-inputs":
		if r.Key == "" || r.Release == nil || r.Observation == nil || r.Observation.Key != r.Key || r.Volume != nil {
			return r, ErrCatalog
		}
	case "settle-socket":
		if r.Key == "" || r.Release == nil || len(r.Release.Proof.Secrets) == 0 || len(r.Release.Proof.Volumes) != 0 || r.Observation != nil || r.Volume != nil {
			return r, ErrCatalog
		}
	case "volume-ready":
		if r.Key == "" || r.Volume == nil || r.Observation == nil || r.Observation.Key != r.Key || r.Release != nil {
			return r, ErrCatalog
		}
	default:
		return r, ErrCatalog
	}
	return r, nil
}

// Execution returns an owned execution value. It is a local internal view; any
// network caller must pass the existing current tenant/session read admission.
func (a Apps) Execution(tenant, app string) (deployment.Execution, bool) {
	e, ok := a.lookup(appKey(tenant, app))
	if !ok {
		return deployment.Execution{}, false
	}
	return e.Inventory.Execution()
}
func (a Apps) Origin(tenant, app string) (UserOperation, bool) {
	e, ok := a.lookup(appKey(tenant, app))
	if !ok {
		return UserOperation{}, false
	}
	raw, _ := json.Marshal(e.Origin)
	var op UserOperation
	_ = json.Unmarshal(raw, &op)
	return op, true
}
func (p Policy) authorizeAppStep(s state.State, c access.Catalog, entry appEntry, e deployment.Execution, key string) error {
	if p.authorizeLocalStep(s, c, entry, e, key) != nil {
		return access.ErrDenied
	}
	return p.authorizeAppSourceStep(s, c, entry, e, key)
}

// A held native uses its original BindingSource proof and frozen recipe.
// Current-target local metadata must not replace that already accepted grant.
func (p Policy) authorizeAppSourceStep(s state.State, c access.Catalog, entry appEntry, e deployment.Execution, key string) error {
	if e.Authorize(c, key) != nil {
		return access.ErrDenied
	}
	for _, step := range e.Steps() {
		if step.Key == key {
			return p.authorizeAcceptedStep(s, c, entry, e.Scope().Tenant, step, e.Blueprint().AuthNode(step))
		}
	}
	return access.ErrDenied
}

// authorizeAcceptedStep checks the grants entry was accepted with, and that
// the step's node still holds its owner's resource key.
func (p Policy) authorizeAcceptedStep(s state.State, c access.Catalog, entry appEntry, tenant string, step deployment.Step, node string) error {
	if c.AuthorizeAccepted(entry.Origin.Session, p.Cluster, entry.Origin.At, tenant, step.Action(), node) != nil {
		return access.ErrDenied
	}
	if entry.Sync != nil {
		if c.AuthorizeAccepted(entry.Origin.Session, p.Cluster, entry.Origin.At, tenant, access.ManageCD, "") != nil {
			return access.ErrDenied
		}
		if u := entry.Sync.User; u != nil {
			if c.AuthorizeAccepted(u.Session, p.Cluster, u.At, tenant, access.ManageCD, "") != nil || c.AuthorizeAccepted(u.Session, p.Cluster, u.At, tenant, step.Action(), node) != nil {
				return access.ErrDenied
			}
		}
	}
	if step.Node != "" {
		members, err := p.Members(s)
		if err != nil || !members.ResourceKeyActive(step.Owner) {
			return access.ErrDenied
		}
		peer, ok := members.Entry(step.Node)
		if !ok || !members.OwnsResource(mustCurrentPeer(peer), step.Owner) {
			return access.ErrDenied
		}
	}
	return nil
}

// CheckAcceptedAppStep previews the same current grant checks as prepare/send.
func (p Policy) CheckAcceptedAppStep(s state.State, a Apps, c access.Catalog, tenant, app, key string) error {
	entry, exists := a.lookup(appKey(tenant, app))
	e, active := entry.Inventory.Execution()
	if !exists || !active {
		return access.ErrDenied
	}
	return p.authorizeAppStep(s, c, entry, e, key)
}

func (p Policy) reduceAppProgress(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if p.why != nil {
		return p.reduceAppProgressStep(s, cmd)
	}
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceAppProgressStep(s, cmd)
	noteAppProgressRefusal(s.Index(), cmd, code, why, writes)
	return writes, code
}

func (p Policy) reduceAppProgressStep(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.appProgress(s, cmd)
	if err != nil {
		p.note("the report is not a valid app progress report: " + err.Error())
		return p.noteAt(state.Forbidden)
	}
	a, err := p.Apps(s)
	if err != nil {
		p.note("the app book cannot be read: " + err.Error())
		return p.noteAt(state.Invalid)
	}
	entry, ok := a.lookup(appKey(r.Tenant, r.App))
	if !ok || r.Expected > entry.Inventory.Revision() {
		return state.Refuse("no app of that name, or the report is from a later revision")
	}
	// An observation is checked by its sequence and a stage report by its
	// stage record. Only whole-app transitions need the exact app revision.
	switch {
	case cmd.Target == state.AppObservationTarget && r.Action == "observe":
	case r.Action == "resolve-images":
		// Checked by the operation and by the deploy still waiting for its
		// tags, so progress on other stages meanwhile does not reject it.
	case r.Stage != "":
		if e, ok := entry.Inventory.Execution(); !ok || e.StageDigest(r.Key) != r.Stage {
			return nil, state.ConditionFailed
		}
	case entry.Inventory.Revision() != r.Expected:
		return nil, state.ConditionFailed
	}
	if isRetirementAction(r.Action) {
		return p.reduceAppRetirement(s, r, a, entry)
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.ActiveOperation() != r.Operation || r.At < uint64(entry.Origin.At) {
		return state.Refuse("the report is for another operation than the app's active one")
	}
	if r.Action == "bind-inputs" || r.Action == "release-inputs" || r.Action == "settle-socket" {
		if r.Release != nil && r.Release.Carried && (r.Action != "release-inputs" || !cmd.Uses(buildinfo.From(buildinfo.AppCarriedReleaseV1))) {
			p.note("a carried release needs the app-carried-release feature on a release-inputs report")
			return p.noteAt(state.Invalid)
		}
		return p.reduceAppBinding(s, r, a, entry, e)
	}
	if r.Action == "volume-ready" {
		return p.reduceAppVolumeReady(s, r, a, entry, e)
	}
	if r.Action == "project-dns" {
		return p.reduceAppDNS(s, r, a, entry, e)
	}
	c, err := p.Catalog(s)
	if err != nil {
		p.note("the control catalog cannot be read: " + err.Error())
		return p.noteAt(state.Invalid)
	}
	if r.Action == "advance-wave" {
		for _, step := range e.Steps() {
			if p.authorizeAppStep(s, c, entry, e, step.Key) != nil {
				p.note("advance-wave: the reporter does not own step " + step.Key)
				return p.noteAt(state.Forbidden)
			}
		}
		updated, err := entry.Inventory.AdvanceReplacement(entry.Inventory.Revision(), c, r.At)
		if err != nil {
			return appRefusal("the replacement cannot advance", err)
		}
		entry.Inventory = updated
		a.setEntry(appKey(r.Tenant, r.App), entry)
		return p.appsCheckpoint(s, a, r.At)
	}
	if r.Action == "abandoned-gone" {
		return p.reduceAbandonedGone(s, c, cmd, r, a, entry, e)
	}
	if r.Action == "prepare" || r.Action == "send" {
		stage, _ := e.Stage(r.Key)
		retirement, retiring := entry.Inventory.Retirement()
		if retiring && !(r.Action == "prepare" && e.ReplacementAllows(r.Key)) && !(r.Action == "send" && retirement.Down && stage.ReplayDue()) {
			why := r.Action + " of " + r.Key + ": the app is retiring originals"
			if rep, ok := e.Replacement(); ok {
				why += " (replacement phase " + rep.Phase + ")"
			}
			if r.Action == "prepare" {
				why += " and the wave does not release this step yet"
			} else {
				why += " and only a prepare of a released step is taken"
			}
			p.note(why)
			return p.noteAt(state.Forbidden)
		}
		if p.authorizeAppStep(s, c, entry, e, r.Key) != nil {
			p.note(r.Action + " of " + r.Key + ": the reporter does not own this step or may not deploy it")
			return p.noteAt(state.Forbidden)
		}
	}
	switch r.Action {
	case "resolve-images":
		if !e.TagHeld() {
			e, err = e.ResolveImages(e.Revision(), r.Images)
			break
		}
		// A begin-app holding for its tags is planned again, with the
		// submitter's planning inputs as at Begin, when a kept Task's tag
		// moved (deployment.ResolveDeployImages).
		ctx, planErr := p.AppPlanning(s, entry.Origin.Change.Principal, r.Tenant)
		if planErr != nil {
			e, err = e.ResolveImages(e.Revision(), r.Images)
			break
		}
		ctx.Features[deployment.FeatureIngressSharedRuntime] = cmd.Uses(buildinfo.From(buildinfo.AppIngressSharedRuntimeV1))
		ctx.Features[deployment.FeatureFailedBase] = cmd.Uses(buildinfo.From(buildinfo.AppFailedBaseV1))
		ctx.Features[deployment.FeatureTagHoldPlan] = cmd.Uses(buildinfo.From(buildinfo.AppTagHoldPlanV1))
		ctx.Features[deployment.FeatureIngressRouteSet] = cmd.Uses(buildinfo.From(buildinfo.AppIngressRouteSetV1))
		ctx.Features[deployment.FeatureIngressServiceSet] = true
		ctx.Features[deployment.FeatureIngressLineClose] = cmd.Uses(buildinfo.From(buildinfo.AppIngressLineCloseV1))
		scope := e.Scope()
		carryDomainPermit(&ctx, entry)
		ctx.Project, ctx.Deployment, ctx.DefaultNode = scope.App, scope.Deployment, e.Blueprint().CDDefaultNode()
		if cmd.Uses(buildinfo.From(buildinfo.AppBindingNeedsV1)) {
			entry.Inventory = entry.Inventory.WithBoundNeeds(a.BoundNeeds(r.Tenant, r.App))
		}
		replanned, next, replanErr := entry.Inventory.ResolveDeployImages(c, ctx, r.Images)
		if replanErr != nil {
			return appRefusal("the images cannot be resolved", replanErr)
		}
		if next == nil {
			entry.Inventory = replanned
			a.setEntry(appKey(r.Tenant, r.App), entry)
			return p.appsCheckpoint(s, a, r.At)
		}
		e = *next
	case "prepare":
		e, _, err = e.Prepare(c, e.Revision(), r.Key, s.Object(r.Key), r.At)
	case "send":
		stage, ok := e.Stage(r.Key)
		if !ok || !stage.Sendable() {
			return state.Refuse("the stage is not sendable")
		}
		e, _, err = e.Send(c, e.Revision(), r.Key, r.At)
	case "replay":
		// The stage's owner lost the answer to the command it sent: it may
		// send that command once more by itself, under the checks of "app
		// resend". A second loss is left to the operator.
		stage, ok := e.Stage(r.Key)
		if !ok || stage.Command == nil || stage.Replay != nil {
			return state.Refuse("the stage has no command still to be resent by its owner")
		}
		if retirement, retiring := entry.Inventory.Retirement(); retiring && !retirement.Down {
			return state.Refuse("the app is replacing originals")
		}
		if !p.reportsFor(s, r.Reporter, e.Steps(), r.Key) || p.authorizeAppStep(s, c, entry, e, r.Key) != nil {
			return state.Refuse("only the stage's owner may resend its command")
		}
		e, err = e.AuthorizeReplay(e.Revision(), r.Key, r.RequestID, state.Digest(*stage.Command), s)
	case "unknown":
		stage, ok := e.Stage(r.Key)
		if !ok || stage.Command == nil || stage.Journal.Pending == nil || stage.Journal.Pending.Phase != reconcile.Dispatched {
			return state.Refuse("the stage has no dispatched command pending")
		}
		if _, applied := deployment.AppliedResult(s, *stage.Command); applied {
			return state.Refuse("the stage's command is already applied")
		}
		e, err = e.Unknown(e.Revision(), r.Key)
	case "collect":
		stage, ok := e.Stage(r.Key)
		if !ok || stage.Command == nil {
			return state.Refuse("the stage has no command")
		}
		if r.Refused != nil && !p.reportsFor(s, r.Reporter, e.Steps(), r.Key) {
			return state.Refuse("a refusal is taken only from the stage's owner")
		}
		result, applied := deployment.AppliedResult(s, *stage.Command)
		if applied && r.Refused != nil {
			return state.Refuse("the stage's command is applied, so it was not refused")
		}
		if !applied {
			// A refusal leaves nothing in the state: the owner of the stage
			// reports the code it was answered. Only the stage's own command
			// (and a retirement, which takes no collect) writes the object,
			// so an applied command cannot read as refused.
			if r.Refused == nil {
				return state.Refuse("the stage's command is not applied")
			}
			o := s.Object(stage.Command.Key)
			result = state.Result{Code: *r.Refused, Index: s.Index(), Revision: o.Revision, Generation: o.Generation}
		}
		e, err = e.Commit(e.Revision(), r.Key, *stage.Command, result)
	case "expire-observation":
		e, err = e.ExpireObservation(e.Revision(), r.Key, r.ExpireSequence, r.At, AppObservationMaxAge)
	case "observe":
		// Owner facts can be relayed by an installed member; the core verifies the
		// exact original command/native/owner/generation/signature and sequence.
		e, err = e.Observe(e.Revision(), *r.Observation, r.At)
	case "finish":
		if a.carryingSource(entry) {
			// An in-place Task update is done only once bind-inputs carried
			// its binding to the new position; a later Begin replaces the
			// execution that proves the older one.
			return state.Refuse("the task's inputs are not bound to the new position yet")
		}
		e, err = e.Finish(e.Revision(), r.At)
	}
	if err != nil {
		var input *deployment.InputError
		if errors.As(err, &input) && input.Code == "REPLACEMENT_WAVE_PENDING" {
			p.note(e.WavePendingWhy(r.Key))
		}
		return appRefusal("the execution refused the report", err)
	}
	entry.Inventory, err = p.advanceAppInventory(s, entry.Inventory, e)
	if err != nil {
		return appRefusal("the inventory cannot advance", err)
	}
	a.setEntry(appKey(r.Tenant, r.App), entry)
	return p.appsCheckpoint(s, a, r.At)
}

// AdmitAppMutation grants no persistent rights. It authorizes only the exact
// Dispatched original command from an accepted app, with current authority or
// its original signed, bounded standalone cleanup policy.
// Activation in a product engine also requires its typed native projector.
func (p Policy) AdmitAppMutation(s state.State, cmd state.Command) bool {
	if cmd.Kind != state.Mutate || cmd.Target != "" || cmd.Rights != 0 || cmd.Epoch != s.ModuleEpoch() {
		return false
	}
	p, err := p.Current(s)
	if err != nil {
		return false
	}
	a, err := p.Apps(s)
	if err != nil {
		return false
	}
	if p.admitAppRemoval(s, a, cmd) {
		return true
	}
	if !strings.HasPrefix(cmd.Actor, "user/") || cmd.Delete {
		return false
	}
	if strings.HasPrefix(cmd.Key, "workload/task/") {
		var goal deployment.GoalCommand
		if json.Unmarshal([]byte(cmd.Value), &goal) != nil {
			return false
		}
		image, err := cacheGoalImage([]byte(cmd.Value))
		if err != nil || p.imageCacheAvailable(s, goal.Node, image) != nil {
			return false
		}
	}
	c, err := p.Catalog(s)
	if err != nil {
		return false
	}
	for _, key := range a.pendingStageApps(cmd.Key) {
		entry := a.entry(key)
		e, ok := entry.Inventory.Execution()
		if !ok || e.Status() == "Paused" || e.Status() == "Stopping" || e.Status() == "Closed" || e.Status() == "Succeeded" {
			continue
		}
		stage, ok := e.StageCommand(cmd.Key)
		if !ok || stage.Command == nil || *stage.Command != cmd || stage.Result != nil || !stage.HasPending || stage.Pending != reconcile.Dispatched && stage.Pending != reconcile.RecoveryRequired {
			continue
		}
		return p.authorizeAppStep(s, c, entry, e, cmd.Key) == nil
	}
	return false
}

// reportsFor reports whether reporter owns the step: the owner of its stage,
// or any voting member for a step with no owner, which the leader reports.
func (p Policy) reportsFor(s state.State, reporter [32]byte, steps []deployment.Step, key string) bool {
	for _, step := range steps {
		if step.Key != key {
			continue
		}
		if step.Owner != ([32]byte{}) {
			return p.ownsResource(s, reporter, step.Owner)
		}
		members, err := p.Members(s)
		return err == nil && members.WorkKey(reporter)
	}
	return false
}

// validateAppCommands links every stored app goal back to its frozen command:
// to the result the app record holds, or, before the collect, to the open
// journal entry that dispatched it.
func (p Policy) validateAppCommands(s state.State, a Apps) error {
	bound := map[string]bool{}
	for _, entry := range a.each() {
		e, ok := entry.Inventory.Execution()
		if ok {
			for _, step := range e.Steps() {
				stage, _ := e.StageCommand(step.Key)
				if stage.Command == nil {
					continue
				}
				cmd := *stage.Command
				o := s.Object(cmd.Key)
				if !o.Present || o.Value != cmd.Value {
					continue
				}
				if stage.Result != nil {
					if result := *stage.Result; result.Code != state.Applied || result.Revision != o.Revision || result.Generation != o.Generation {
						return invariantFailure("step-result-stale")
					}
				} else {
					// A surge target (Renew) gives the present object a new
					// generation, like a create; any other present base keeps it.
					base, present, known := e.PreparationBase(step.Key)
					if !known || !stage.HasPending || (stage.Pending != reconcile.Dispatched && stage.Pending != reconcile.RecoveryRequired) || cmd.Expected != base.Revision || o.Revision <= cmd.Expected || present && !cmd.Renew && o.Generation != base.Generation || (!present || cmd.Renew) && o.Generation != o.Revision {
						return invariantFailure("step-unrecorded")
					}
				}
				bound[cmd.Key] = true
			}
		}
		for _, claim := range entry.readClaims() {
			o := s.Object(claim.Step.Key)
			if o.Present && o.Value == claim.Command.Value && o.Revision == claim.Result.Revision && o.Generation == claim.Result.Generation && claim.Result.Code == state.Applied {
				bound[claim.Step.Key] = true
			}
		}
		// The generation a takeover left behind stays the object until the
		// stage's own renewal replaces it.
		if e, ok := entry.Inventory.Execution(); ok {
			for _, step := range e.Steps() {
				stage, _ := e.Stage(step.Key)
				if old := stage.Abandoned; old != nil {
					if o := s.Object(step.Key); o.Present && o.Value == old.Command.Value && o.Revision == old.Result.Revision && o.Generation == old.Result.Generation {
						bound[step.Key] = true
					}
				}
			}
		}
		if retirement, ok := entry.Inventory.Retirement(); ok {
			for _, target := range retirement.Targets {
				for _, m := range []*deployment.Mutation{target.Drain, target.Proof, target.Delete} {
					if m == nil || m.Command.Delete {
						continue
					}
					o := s.Object(m.Command.Key)
					if !o.Present || o.Value != m.Command.Value {
						continue
					}
					if m.Result != nil {
						if result := *m.Result; result.Code != state.Applied || result.Revision != o.Revision || result.Generation != o.Generation {
							return invariantFailure("retirement-result-stale")
						}
					} else if o.Revision <= m.Command.Expected || o.Generation != target.Original.Result.Generation || m.Journal.Pending == nil || (m.Journal.Pending.Phase != reconcile.Dispatched && m.Journal.Pending.Phase != reconcile.RecoveryRequired) {
						return invariantFailure("retirement-unrecorded")
					}
					bound[m.Command.Key] = true
				}
			}
		}
	}
	for key, o := range s.SharedObjects() {
		if !o.Present || !strings.HasPrefix(key, "network/") && !strings.HasPrefix(key, "workload/") && !strings.HasPrefix(key, "ingress/") {
			continue
		}
		var head struct{ Kind string }
		if json.Unmarshal([]byte(o.Value), &head) != nil || head.Kind == "" {
			continue
		}
		var g deployment.GoalCommand
		if canonical([]byte(o.Value), &g) != nil || g.Schema != 1 || g.Cluster != p.Cluster || !bound[key] {
			return invariantFailure("unbound-goal")
		}
	}
	return nil
}

// reduceAbandonedGone records that the generation a takeover left behind is
// gone: on its owner's signature, or, with no signature, on the node cleanup
// of an owner that left the cluster.
func (p Policy) reduceAbandonedGone(s state.State, c access.Catalog, cmd state.Command, r AppProgress, a Apps, entry appEntry, e deployment.Execution) (map[string][]byte, state.Code) {
	stage, ok := e.Stage(r.Key)
	if !ok || stage.Abandoned == nil {
		return state.Refuse("no abandoned generation for that key")
	}
	lost := len(r.Abandoned.Gone) == 0
	owner := stage.Abandoned.Step.Owner
	if !cmd.Uses(buildinfo.From(buildinfo.AppDeploymentTakeoverV1)) || !lost && (r.Reporter != owner || p.authorizeAppStep(s, c, entry, e, r.Key) != nil) {
		p.note(r.Action + " of " + r.Key + ": the report names no takeover, or the reporter does not own this step")
		return p.noteAt(state.Forbidden)
	}
	// The stage's object moved on before the old native was closed.
	if o := s.Object(r.Key); o.Present && o.Generation <= r.Abandoned.Generation {
		return state.Refuse("the object still holds the abandoned generation")
	}
	var extra map[string][]byte
	var updated deployment.Inventory
	var err error
	if lost {
		members, membersErr := p.Members(s)
		if membersErr != nil || !members.WorkKey(r.Reporter) {
			return p.noteAt(state.Forbidden)
		}
		cleanup, at, done := p.abandonedBy(s, r.Key, r.Abandoned.Generation)
		if !done || members.WorkKey(cleanup.Key) || members.MemberKey(owner) {
			return state.Refuse("the target is not abandoned by a removed node")
		}
		for _, b := range a.bindings.Live() {
			source, ok := a.BindingSource(b.Digest())
			if !ok || source.Task.Key != r.Key || source.Task.Generation != r.Abandoned.Generation {
				continue
			}
			more, code := p.releaseBindingAbandoned(s, &a, b)
			if code != state.Applied {
				return nil, code
			}
			if extra == nil {
				extra = map[string][]byte{}
			}
			maps.Copy(extra, more)
		}
		updated, err = entry.Inventory.AbandonedLost(entry.Inventory.Revision(), r.Key, r.Abandoned.Generation, at)
	} else {
		for _, b := range a.bindings.Live() {
			if source, ok := a.BindingSource(b.Digest()); ok && source.Task.Key == r.Key && source.Task.Generation == r.Abandoned.Generation {
				return state.Refuse("the abandoned generation still holds its input binding")
			}
		}
		updated, err = entry.Inventory.AbandonedGone(entry.Inventory.Revision(), r.Key, r.Abandoned.Generation, r.Abandoned.Gone)
	}
	if err != nil {
		return appRefusal("the abandoned generation cannot be closed", err)
	}
	if updated, err = updated.TrimRetiredBackends(); err != nil {
		return appRefusal("the stored observations cannot be trimmed", err)
	}
	entry.Inventory = updated
	a.setEntry(appKey(r.Tenant, r.App), entry)
	writes, code := p.appsCheckpoint(s, a, r.At)
	if code != state.Applied {
		return nil, code
	}
	for key, value := range extra {
		writes[key] = value
	}
	return writes, state.Applied
}
