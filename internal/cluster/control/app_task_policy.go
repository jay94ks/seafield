// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// AppTaskPolicyReport is the Task owner's report that the engine, not the
// app, stopped one of its app Tasks: an engine stop (sfcd engine-stop or the
// engine's own shutdown) or a server reboot found it gone. The reducer turns
// it into a TaskRestart row that starts the same container again through
// the ordinary task restart path (permit, activation fence, receipts,
// restart evidence), as for a fixed standalone container (S9, Jay 2026-11-27
// and 2026-11-29 16:19 KST). An app Task that ended on its own is not
// reported. The engine says which it was (seafield.stopped-by); the owner
// keeps that list locally (app engine_stopped.go).
type AppTaskPolicyReport struct {
	Type                   string `json:",omitempty"` // reportType, stamped by the leader (R18 S8)
	Schema                 uint8
	Kind, Action, Reason   string
	Tenant, App            string
	Cluster, Reporter      [32]byte
	Registration           [32]byte
	Target                 containerops.Target
	RootRevision, Expected uint64
	Epoch                  uint64
	At                     int64
	Signature              []byte
	ResourceOwner          *[32]byte `json:",omitempty"`
	// TaskStart is set in a cluster with buildinfo.AppTaskStartV1: a start
	// of this stop that ended without the container starting is tried again.
	TaskStart bool `json:",omitempty"`
	// KeptTask is set in a cluster with buildinfo.AppKeptTaskStartV1: the
	// container may be one a later deploy kept.
	KeptTask bool `json:",omitempty"`
}

const appTaskPolicyKind = "app-task-policy"

// appTaskEnded is the reason of a start after the container ended on its own
// with a code other than 0, for a service with wait_for or an exit check.
const appTaskEnded = "ended"

// AppTaskEnded is that reason for the owner's report.
const AppTaskEnded = appTaskEnded

func (AppTaskPolicyReport) reportType() string { return appTaskPolicyKind }

func (q AppTaskPolicyReport) resourceOwner() [32]byte {
	if q.ResourceOwner != nil {
		return *q.ResourceOwner
	}
	return q.Reporter
}

func AppTaskPolicyBytes(q AppTaskPolicyReport) []byte {
	q.Type = q.reportType()
	q.Signature = nil
	raw, _ := json.Marshal(q)
	return append([]byte("sfc-app-task-policy-1\x00"), raw...)
}

func (q AppTaskPolicyReport) Command() (state.Command, error) {
	q.Type = q.reportType()
	raw, err := json.Marshal(q)
	if err != nil {
		return state.Command{}, err
	}
	c := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(q.Reporter[:]), Epoch: q.Epoch, Key: AppsKey, Expected: q.RootRevision, Value: string(raw)}
	var list []buildinfo.Feature
	if q.TaskStart {
		list = append(list, buildinfo.AppTaskStartV1)
	}
	if q.KeptTask {
		list = append(list, buildinfo.AppKeptTaskStartV1)
	}
	if q.Reason == appTaskEnded {
		list = append(list, buildinfo.AppWaitForV1)
	}
	if len(list) != 0 {
		c.Features, _ = buildinfo.NewFeatures(list...)
	}
	c.RequestID = state.ReportRequestID(c)
	_, err = state.EncodeCommand(c)
	return c, err
}

// AppStartDelay is how many seconds after a failed start of a stopped app
// Task the next one may be planned: 10, doubling up to 5 minutes.
func AppStartDelay(tries uint8) uint64 {
	return min(uint64(10)<<min(tries, 5), 300)
}

// maxStartFailure bounds the recorded reason of a failed start.
const maxStartFailure = 256

func validStartFailure(s string) bool {
	return len(s) <= maxStartFailure && !strings.ContainsAny(s, "\x00\r\n")
}

// StartFailureText is err as a recorded reason of a failed start.
func StartFailureText(err string) string {
	err = strings.Join(strings.Fields(strings.ReplaceAll(err, "\x00", " ")), " ")
	if len(err) > maxStartFailure {
		err = strings.ToValidUTF8(err[:maxStartFailure], "")
	}
	return err
}

// AppStartDue is when the next start of owner's Task key may be planned
// after a failed one; false when its last start did not fail.
func (a Apps) AppStartDue(owner [32]byte, key string) (uint64, bool) {
	for _, e := range a.entries {
		for _, r := range e.TaskRestarts {
			if r.AppPolicy != nil && r.Plan.Container.Owner == owner && r.Plan.Container.Instance == key && r.Control != nil && r.Control.Phase == checker.ControlCanceled {
				return r.At + AppStartDelay(r.Tries), true
			}
		}
	}
	return 0, false
}

func validAppTaskPolicyFields(q AppTaskPolicyReport, cluster [32]byte) bool {
	return q.Schema == 1 && q.Kind == appTaskPolicyKind && q.Action == "restart" && (q.Reason == "engine-stopped" || q.Reason == appTaskEnded) && q.Cluster == cluster && q.At > 0 && q.At != math.MaxInt64 && q.Expected > 0 && lifecycle.ValidID(q.Tenant) && lifecycle.ValidID(q.App) && q.Registration != ([32]byte{}) && q.Target.Valid() && q.Target.Standalone == "" && q.Target.Cluster == cluster && q.Target.Tenant == q.Tenant && q.Target.App == q.App && q.Target.Owner == q.resourceOwner() && q.Target.NativeID != "" && q.Target.StartedAt != "" && ed25519.Verify(q.Reporter[:], AppTaskPolicyBytes(q), q.Signature)
}

func (p Policy) appTaskPolicyReport(s state.State, cmd state.Command) (AppTaskPolicyReport, error) {
	var q AppTaskPolicyReport
	if cmd.Kind != state.ModuleReport || cmd.Key != AppsKey || canonical([]byte(cmd.Value), &q) != nil || q.Epoch != s.ModuleEpoch() || !validAppTaskPolicyFields(q, p.Cluster) {
		return q, access.ErrDenied
	}
	original, err := q.Command()
	members, e := p.Members(s)
	// The current key reports for the Task's owner key, also one the node
	// had before a key rotation (NK4).
	if err != nil || original != cmd || e != nil || !members.MemberKey(q.Reporter) || !p.ownsResource(s, q.Reporter, q.resourceOwner()) || !members.ResourceKeyForNode(q.Target.Node, q.resourceOwner()) {
		return q, access.ErrDenied
	}
	return q, nil
}

// AppTaskWork is one of an owner's app Tasks (not standalone) as the Apps
// inventory last saw it.
type AppTaskWork struct {
	Tenant, App  string
	Registration [32]byte
	Target       containerops.Target
	Exited       bool
	// ExitCode and ExitedAt (Unix ns) are the exit's when Exited.
	ExitCode int
	ExitedAt int64
	// Waits are the service's wait_for entries.
	Waits []deployment.ServiceWait
	// ExitCheck: the service has a lifecycle check of phase exit. Exposed is
	// read with it: a gateway line reaches the service or another depends on it.
	ExitCheck, Exposed bool
	// Ordinary: an end with a code other than 0 is tried again too. Only a
	// Task with wait_for or an exit check, while no deploy of its app is under
	// way.
	Ordinary bool
}

// AppTaskWork lists the owner's Tasks of apps that want them running: not
// down, not retiring, not syncing. kept is whether the cluster has
// buildinfo.AppKeptTaskStartV1 (appEntry.observed).
func (a Apps) AppTaskWork(owner [32]byte, kept bool) []AppTaskWork {
	var out []AppTaskWork
	for _, e := range a.entries {
		if e.Standalone != nil || e.Down != nil || e.PendingSync != nil {
			continue
		}
		if _, retiring := e.Inventory.Retirement(); retiring {
			continue
		}
		for _, c := range e.Inventory.Claims() {
			c = e.observed(c, kept)
			if t, ok := a.appTaskTarget(e, c, owner); ok {
				w := AppTaskWork{Tenant: t.Tenant, App: e.Inventory.Scope().App, Registration: appRegistrationDigest(e.Origin), Target: t}
				if exit := c.Observation.Exit; exit != nil {
					w.Exited, w.ExitCode, w.ExitedAt = true, exit.Code, exit.FinishedAt
				}
				w.Waits, w.ExitCheck = taskStartRules(c, w.App)
				if len(w.Waits) > 0 || w.ExitCheck {
					if x, ok := e.Inventory.Execution(); ok {
						w.Ordinary = x.Status() == "Succeeded" || x.Status() == "Failed"
						w.Exposed = w.ExitCheck && x.Blueprint().Exposed(t.Service)
					}
				}
				out = append(out, w)
			}
		}
	}
	slices.SortFunc(out, func(x, y AppTaskWork) int {
		if x.Target.Instance < y.Target.Instance {
			return -1
		}
		if x.Target.Instance > y.Target.Instance {
			return 1
		}
		return 0
	})
	return out
}

// UserControlledSince reports whether a user stopped or restarted owner's
// Task key at or after since (Unix seconds).
func (a Apps) UserControlledSince(owner [32]byte, key string, since int64) bool {
	for _, e := range a.entries {
		for _, r := range e.TaskRestarts {
			if r.AppPolicy == nil && r.Policy == nil && r.Plan.Container.Owner == owner && r.Plan.Container.Instance == key && int64(r.At) >= since {
				return true
			}
		}
	}
	return false
}

// UserControlledStart reports whether a user stopped or restarted the run of
// container native that began at started (Unix ns): an operation names the run
// it was made against, so the one that caused this run does not match.
func (a Apps) UserControlledStart(owner [32]byte, key, native string, started int64) bool {
	for _, e := range a.entries {
		for _, r := range e.TaskRestarts {
			c := r.Plan.Container
			if r.AppPolicy != nil || r.Policy != nil || c.Owner != owner || c.Instance != key || c.NativeID != native {
				continue
			}
			if at, err := time.Parse(time.RFC3339Nano, c.StartedAt); err == nil && at.UnixNano() == started {
				return true
			}
		}
	}
	return false
}

// taskStartRules are what the Task's frozen goal says about starting it
// again: its wait_for entries and whether it has an exit check.
func taskStartRules(c deployment.Claim, app string) ([]deployment.ServiceWait, bool) {
	if !strings.Contains(c.Command.Value, "wait_for") && !strings.Contains(c.Command.Value, "WaitFor") && !strings.Contains(c.Command.Value, "Exit") {
		return nil, false
	}
	var goal deployment.GoalCommand
	var service deployment.ComposeService
	if json.Unmarshal([]byte(c.Command.Value), &goal) != nil || json.Unmarshal(goal.Config, &service) != nil {
		return nil, false
	}
	var out []deployment.ServiceWait
	for _, w := range service.Sfc.WaitFor {
		out = append(out, deployment.ServiceWait{App: cmp.Or(w.App, app), Target: w.Service, Condition: w.Needs()})
	}
	return out, hasExitCheck(service)
}

func hasExitCheck(s deployment.ComposeService) bool {
	return s.LifecycleProgram != nil && s.LifecycleProgram.Exit != nil
}

// observed is c with the newest observation of its container when kept is
// set. A deploy that changes nothing about a Task keeps its claim, and the
// Task's observations from then on belong to that deploy's stage
// (taskClaimObservation); the claim's own ends there.
func (e appEntry) observed(c deployment.Claim, kept bool) deployment.Claim {
	if !kept {
		return c
	}
	if execution, ok := e.Inventory.Execution(); ok {
		if stage, ok := execution.Stage(c.Step.Key); ok {
			c.Observation = taskClaimObservation(c, stage)
		}
	}
	return c
}

// observedClaim is Claim with the newest observation, for reads.
func (a Apps) observedClaim(tenant, app string, ref deployment.ObjectRef) (deployment.Claim, bool) {
	c, ok := a.Claim(tenant, app, ref)
	if !ok {
		return c, false
	}
	return a.entries[appKey(tenant, app)].observed(c, true), true
}

func (a Apps) appTaskTarget(e appEntry, c deployment.Claim, owner [32]byte) (containerops.Target, bool) {
	if c.Step.Kind != "task" || c.Step.Owner != owner || c.Removed || c.Observation == nil || c.Observation.Released || c.Observation.StartedAt <= 0 {
		return containerops.Target{}, false
	}
	bound, ok := a.Binding(deployment.ObjectRef{Key: c.Step.Key, Generation: c.Result.Generation, Revision: c.Result.Revision})
	if !ok {
		return containerops.Target{}, false
	}
	u := bound.Needs().Use
	t := containerops.Target{Cluster: e.Inventory.Scope().Cluster, Owner: owner, Binding: bound.Digest(), Tenant: u.Tenant, App: u.App, Service: u.Service, Node: u.Node, Instance: c.Step.Key, Generation: c.Result.Generation, Revision: c.Result.Revision, NativeID: c.Observation.Native, StartedAt: time.Unix(0, c.Observation.StartedAt).UTC().Format(time.RFC3339Nano)}
	return t, t.Valid()
}

func appTaskPolicyID(q AppTaskPolicyReport) string {
	d := sha256.Sum256(AppTaskPolicyBytes(q))
	return "app-task-restart-" + hex.EncodeToString(d[:16])
}

func (p Policy) reduceAppTaskPolicy(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	q, err := p.appTaskPolicyReport(s, cmd)
	if err != nil {
		p.note("the report is not from this Task's server")
		return nil, state.Forbidden
	}
	a, err := p.Apps(s)
	if err != nil {
		return nil, state.Invalid
	}
	key := appKey(q.Tenant, q.App)
	e, ok := a.entries[key]
	if !ok || e.Standalone != nil || q.Registration != appRegistrationDigest(e.Origin) || q.At < e.Origin.At {
		p.note("the app was deployed again or removed since")
		return nil, state.TaskNotDesiredRunning
	}
	if _, retiring := e.Inventory.Retirement(); retiring || e.Down != nil || e.PendingSync != nil {
		p.note("the app is down, being removed or waits for a sync")
		return nil, state.TaskNotDesiredRunning
	}
	t := q.Target
	claim, ok := a.Claim(q.Tenant, q.App, deployment.ObjectRef{Key: t.Instance, Generation: t.Generation, Revision: t.Revision})
	if !ok || claim.Removed {
		p.note("the app no longer has this container")
		return nil, state.TaskNotDesiredRunning
	}
	kept := cmd.Uses(buildinfo.From(buildinfo.AppKeptTaskStartV1))
	claim = e.observed(claim, kept)
	current, ok := a.appTaskTarget(e, claim, q.resourceOwner())
	if !ok || current != t || claim.Observation.Exit == nil || claim.Observation.OwnerBoot == "" || !claim.Observation.Live(uint64(q.At)) {
		p.note("the stored report of this container is another start of it, not an exit, or expired")
		return nil, state.TaskIdentityChanged
	}
	e = pruneStandalonePolicyRestarts(e, kept)
	retry := -1
	for i, old := range e.TaskRestarts {
		// One restart per stop (same container and start), and none while
		// another restart of the Task runs.
		if old.Plan.Container.Instance != t.Instance {
			continue
		}
		if old.Control == nil || !old.Control.Terminal() {
			p.note("another restart of it has not finished: " + old.Operation())
			return nil, state.TaskRestartPending
		}
		if old.AppPolicy == nil || old.Plan.Container.NativeID != t.NativeID || old.Plan.Container.Generation != t.Generation || old.Plan.Container.StartedAt != t.StartedAt {
			continue
		}
		// Under app-task-start a canceled start, which did not start the
		// container, is planned again after a delay.
		if !cmd.Uses(buildinfo.From(buildinfo.AppTaskStartV1)) || old.Control.Phase != checker.ControlCanceled || uint64(q.At) < old.At+AppStartDelay(old.Tries) {
			p.note("this stop already had its start: " + old.Operation() + " " + string(old.Control.Phase))
			return nil, state.TaskRestartPending
		}
		retry = i
	}
	var tries uint8
	var failure string
	if retry >= 0 {
		// The new try replaces the failed one.
		old := e.TaskRestarts[retry]
		tries, failure = min(old.Tries, 254)+1, old.Failure
		e.TaskRestarts = slices.Delete(slices.Clone(e.TaskRestarts), retry, retry+1)
	}
	var room bool
	if e, room = makeTaskRestartRoom(e, kept); !room {
		return state.Refuse("the task restart list is full")
	}
	c, err := p.Catalog(s)
	if err != nil {
		p.note("the account book cannot be read")
		return nil, state.Forbidden
	}
	if c.OperationAllowed(e.Origin.Session, e.Origin.Change.Action) != nil {
		p.note("the account or login key that deployed the app changed since, or may no longer " + e.Origin.Change.Action)
		return nil, state.Forbidden
	}
	if c.AuthorizeAccepted(e.Origin.Session, p.Cluster, e.Origin.At, q.Tenant, access.Deploy, t.Node) != nil {
		p.note("the account that deployed the app may no longer deploy on this server")
		return nil, state.Forbidden
	}
	var goal deployment.GoalCommand
	var service deployment.ComposeService
	if canonical([]byte(claim.Command.Value), &goal) != nil || canonical(goal.Config, &service) != nil {
		return nil, state.Invalid
	}
	if q.Reason == appTaskEnded && (!cmd.Uses(buildinfo.From(buildinfo.AppWaitForV1)) || len(service.Sfc.WaitFor) == 0 && !hasExitCheck(service) || claim.Observation.Exit.Code == 0) {
		p.note("only a service with wait_for or an exit check is started again after it ended on its own with a code other than 0")
		return nil, state.TaskNotDesiredRunning
	}
	stop, err := engine.ParseStopPolicy(service.StopGracePeriod, service.StopSignal)
	if err != nil {
		return nil, state.Invalid
	}
	grace := 10
	if stop != nil {
		grace = stop.GraceSeconds
	}
	plan := TaskRestartPlan{Schema: 1, Tenant: q.Tenant, App: q.App, InventoryRevision: e.Inventory.Revision(), Action: checker.StartContainer, Registration: q.Registration, Container: t, OwnerBoot: claim.Observation.OwnerBoot, StopGraceSeconds: grace, PreserveNative: true, PreserveWritableLayer: true, PreserveLogs: true}
	plan.Target = taskRestartTarget(plan)
	row := TaskRestartRecord{Origin: e.Origin, AppPolicy: &q, Plan: plan, Revision: 1, At: uint64(q.At), Tries: tries, Failure: failure}
	if _, err = row.InitialControl(); err != nil {
		return nil, state.Invalid
	}
	e.TaskRestarts = append(slices.Clone(e.TaskRestarts), row)
	a.entries[key] = e
	return p.appsCheckpoint(s, a, uint64(q.At))
}

func validAppTaskPolicyRestart(r TaskRestartRecord, scope deployment.AppScope) bool {
	q := r.AppPolicy
	if q == nil || r.Policy != nil || !validAppTaskPolicyFields(*q, scope.Cluster) || q.Tenant != scope.Tenant || q.App != scope.App || q.At < r.Origin.At || q.Registration != appRegistrationDigest(r.Origin) || r.Origin.VerifyOriginal(scope.Cluster) != nil || !r.Plan.Valid() || r.Plan.Action != checker.StartContainer || r.Plan.Container != q.Target || r.Plan.Registration != q.Registration || r.Plan.ManagementTarget != nil || r.Plan.StandaloneRevision != 0 || r.Revision == 0 || r.At < uint64(q.At) {
		return false
	}
	initial, err := r.InitialControl()
	return err == nil && (r.Control == nil || initial.CanAdvanceTo(*r.Control))
}

// ExplainAppTaskPolicy runs the same reducer before an owner sends a report,
// and says which check refused.
func (p Policy) ExplainAppTaskPolicy(s state.State, q AppTaskPolicyReport) (state.Code, string) {
	cmd, err := q.Command()
	if err != nil {
		return state.Invalid, err.Error()
	}
	var why string
	p.why = &why
	writes, code := p.reduceAppTaskPolicy(s, cmd)
	if code != state.Applied && why == "" {
		why = string(writes[""])
	}
	return code, why
}
