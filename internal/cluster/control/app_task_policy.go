// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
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
}

const appTaskPolicyKind = "app-task-policy"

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
	c.RequestID = state.ReportRequestID(c)
	_, err = state.EncodeCommand(c)
	return c, err
}

func validAppTaskPolicyFields(q AppTaskPolicyReport, cluster [32]byte) bool {
	return q.Schema == 1 && q.Kind == appTaskPolicyKind && q.Action == "restart" && q.Reason == "engine-stopped" && q.Cluster == cluster && q.At > 0 && q.At != math.MaxInt64 && q.Expected > 0 && lifecycle.ValidID(q.Tenant) && lifecycle.ValidID(q.App) && q.Registration != ([32]byte{}) && q.Target.Valid() && q.Target.Standalone == "" && q.Target.Cluster == cluster && q.Target.Tenant == q.Tenant && q.Target.App == q.App && q.Target.Owner == q.resourceOwner() && q.Target.NativeID != "" && q.Target.StartedAt != "" && ed25519.Verify(q.Reporter[:], AppTaskPolicyBytes(q), q.Signature)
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
}

// AppTaskWork lists the owner's Tasks of apps that want them running: not
// down, not retiring, not syncing.
func (a Apps) AppTaskWork(owner [32]byte) []AppTaskWork {
	var out []AppTaskWork
	for _, e := range a.entries {
		if e.Standalone != nil || e.Down != nil || e.PendingSync != nil {
			continue
		}
		if _, retiring := e.Inventory.Retirement(); retiring {
			continue
		}
		for _, c := range e.Inventory.Claims() {
			if t, ok := a.appTaskTarget(e, c, owner); ok {
				out = append(out, AppTaskWork{Tenant: t.Tenant, App: e.Inventory.Scope().App, Registration: appRegistrationDigest(e.Origin), Target: t, Exited: c.Observation.Exit != nil})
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
		return nil, state.Forbidden
	}
	a, err := p.Apps(s)
	if err != nil {
		return nil, state.Invalid
	}
	key := appKey(q.Tenant, q.App)
	e, ok := a.entries[key]
	if !ok || e.Standalone != nil || q.Registration != appRegistrationDigest(e.Origin) || q.At < e.Origin.At {
		return nil, state.TaskNotDesiredRunning
	}
	if _, retiring := e.Inventory.Retirement(); retiring || e.Down != nil || e.PendingSync != nil {
		return nil, state.TaskNotDesiredRunning
	}
	t := q.Target
	claim, ok := a.Claim(q.Tenant, q.App, deployment.ObjectRef{Key: t.Instance, Generation: t.Generation, Revision: t.Revision})
	if !ok || claim.Removed {
		return nil, state.TaskNotDesiredRunning
	}
	current, ok := a.appTaskTarget(e, claim, q.resourceOwner())
	if !ok || current != t || claim.Observation.Exit == nil || claim.Observation.OwnerBoot == "" || !claim.Observation.Live(uint64(q.At)) {
		return nil, state.TaskIdentityChanged
	}
	e = pruneStandalonePolicyRestarts(e)
	for _, old := range e.TaskRestarts {
		// One restart per stop (same container and start), and none while
		// another restart of the Task runs.
		if old.Plan.Container.Instance == t.Instance && (old.Control == nil || !old.Control.Terminal() || old.AppPolicy != nil && old.Plan.Container.NativeID == t.NativeID && old.Plan.Container.Generation == t.Generation && old.Plan.Container.StartedAt == t.StartedAt) {
			return nil, state.TaskRestartPending
		}
	}
	var room bool
	if e, room = makeTaskRestartRoom(e); !room {
		return state.Refuse("the task restart list is full")
	}
	c, err := p.Catalog(s)
	if err != nil || c.OperationAllowed(e.Origin.Session, e.Origin.Change.Action) != nil || c.AuthorizeAccepted(e.Origin.Session, p.Cluster, e.Origin.At, q.Tenant, access.Deploy, t.Node) != nil {
		return nil, state.Forbidden
	}
	var goal deployment.GoalCommand
	var service deployment.ComposeService
	if canonical([]byte(claim.Command.Value), &goal) != nil || canonical(goal.Config, &service) != nil {
		return nil, state.Invalid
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
	row := TaskRestartRecord{Origin: e.Origin, AppPolicy: &q, Plan: plan, Revision: 1, At: uint64(q.At)}
	if _, err = row.InitialControl(); err != nil {
		return nil, state.Invalid
	}
	e.TaskRestarts = append(slices.Clone(e.TaskRestarts), row)
	a.entries[key] = e
	return p.appsCheckpoint(s, a, uint64(q.At))
}

// CheckAppTaskPolicy runs the same reducer before an owner sends a report.
func (p Policy) CheckAppTaskPolicy(s state.State, q AppTaskPolicyReport) state.Code {
	cmd, err := q.Command()
	if err != nil {
		return state.Invalid
	}
	_, code := p.reduceAppTaskPolicy(s, cmd)
	return code
}

func validAppTaskPolicyRestart(r TaskRestartRecord, scope deployment.AppScope) bool {
	q := r.AppPolicy
	if q == nil || r.Policy != nil || !validAppTaskPolicyFields(*q, scope.Cluster) || q.Tenant != scope.Tenant || q.App != scope.App || q.At < r.Origin.At || q.Registration != appRegistrationDigest(r.Origin) || r.Origin.VerifyOriginal(scope.Cluster) != nil || !r.Plan.Valid() || r.Plan.Action != checker.StartContainer || r.Plan.Container != q.Target || r.Plan.Registration != q.Registration || r.Plan.ManagementTarget != nil || r.Plan.StandaloneRevision != 0 || r.Revision == 0 || r.At < uint64(q.At) {
		return false
	}
	initial, err := r.InitialControl()
	return err == nil && (r.Control == nil || initial.CanAdvanceTo(*r.Control))
}
