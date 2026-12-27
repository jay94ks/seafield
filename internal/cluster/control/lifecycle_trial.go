// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"sort"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// A trial run of a lifecycle script (`lifecycle-trial`) is refused with a
// result, not a denial, for these: the tenant has no enabled lifecycle
// policy, or the service has no running Task to run it against.
var (
	ErrLifecycleTrialDisabled = errors.New("lifecycle policy is not enabled")
	ErrLifecycleTrialNoTask   = errors.New("no running task")
)

// LifecycleTrialRead is one trial run as the leader handed it to the node
// that runs Target. The node checks it again (LifecycleTrialPermit) before
// it runs and before each probe.
type LifecycleTrialRead struct {
	Session    access.Session
	Tenant     string
	Phase      contract.Phase
	Parameters map[string]string `json:",omitempty"`
	Target     containerops.Target
	Epoch      uint64
}

func (r LifecycleTrialRead) Valid() bool {
	return r.Tenant != "" && r.Target.Valid() && r.Target.NativeID != "" && r.Target.Tenant == r.Tenant && r.Epoch != 0 && validTrialPhase(r.Phase) && len(r.Parameters) <= 64
}

func validTrialPhase(p contract.Phase) bool {
	return p == contract.Startup || p == contract.Readiness || p == contract.Liveness || p == contract.Shutdown
}

// LifecycleTrialTarget picks the Task a trial runs against: instance (a
// Task key) when given, else the service's first running Task, preferring
// one on preferred. The session needs ManageServices on the tenant and the
// Task's node, the same as saving a lifecycle source. A trial does not need
// the Task to be healthy: trying a check on an unhealthy service is the
// point. It returns the tenant's current lifecycle policy as well.
func (p Policy) LifecycleTrialTarget(s state.State, session access.Session, at int64, tenant, app, service, instance string, preferred [32]byte) (containerops.Target, checker.TenantPolicy, error) {
	var out containerops.Target
	p, err := p.Current(s)
	if err != nil {
		return out, checker.TenantPolicy{}, err
	}
	if !validID(tenant) || !validID(app) || !validID(service) || len(instance) > 512 {
		return out, checker.TenantPolicy{}, access.ErrInvalid
	}
	c, err := p.Catalog(s)
	if err != nil || c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.ManageServices, "") != nil || c.OperationAllowed(session, "lifecycle-trial") != nil {
		return out, checker.TenantPolicy{}, access.ErrDenied
	}
	book, err := p.Lifecycles(s)
	if err != nil {
		return out, checker.TenantPolicy{}, err
	}
	policy, found := book.Policy(tenant, 0)
	if !found || !policy.Enabled {
		return out, checker.TenantPolicy{}, ErrLifecycleTrialDisabled
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return out, checker.TenantPolicy{}, err
	}
	members, err := p.Members(s)
	if err != nil {
		return out, checker.TenantPolicy{}, err
	}
	var candidates []containerops.Target
	for _, source := range apps.sources {
		if instance != "" && source.Task.Key != instance {
			continue
		}
		bound, ok := apps.Binding(source.Task)
		if !ok {
			continue
		}
		use := bound.Needs().Use
		if use.Tenant != tenant || use.App != app || use.Service != service {
			continue
		}
		object := s.Object(source.Task.Key)
		var goal deployment.GoalCommand
		if !object.Present || object.Generation != source.Task.Generation || object.Revision != source.Task.Revision || canonical([]byte(object.Value), &goal) != nil || goal.Kind != "task" || goal.Cluster != p.Cluster || goal.Tenant != tenant || goal.App != app || goal.Node != use.Node || goal.Owner != use.NodeKey || !members.WorkKey(goal.Owner) {
			continue
		}
		if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.ManageServices, goal.Node) != nil {
			continue
		}
		claim, ok := apps.observedClaim(tenant, app, source.Task)
		if !ok || claim.Removed || claim.Observation == nil {
			continue
		}
		observed := claim.Observation
		if !observed.Applied || observed.Released || observed.Stopped || observed.Gone || observed.Exit != nil || at <= 0 || !observed.Live(uint64(at)) {
			continue
		}
		native := observed.Native
		if native == "" {
			native = claim.Native
		}
		target := containerops.Target{Cluster: p.Cluster, Owner: goal.Owner, Binding: bound.Digest(), Tenant: tenant, App: app, Service: service, Node: goal.Node, Instance: source.Task.Key, Generation: source.Task.Generation, Revision: source.Task.Revision, NativeID: native}
		if observed.StartedAt > 0 {
			target.StartedAt = time.Unix(0, observed.StartedAt).UTC().Format(time.RFC3339Nano)
		}
		if target.Valid() && target.NativeID != "" {
			candidates = append(candidates, target)
		}
	}
	if len(candidates) == 0 {
		return out, checker.TenantPolicy{}, ErrLifecycleTrialNoTask
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if (a.Owner == preferred) != (b.Owner == preferred) {
			return a.Owner == preferred
		}
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		return a.Instance < b.Instance
	})
	return candidates[0], policy, nil
}

// LifecycleTrialPermit is the running node's check: read still names the
// Task the leader picked, on this node, in this module epoch, and the
// session may still run it. It returns the tenant's current policy, so a
// policy change between the pick and the run is the one that applies.
func (p Policy) LifecycleTrialPermit(s state.State, caller [32]byte, read LifecycleTrialRead, at int64) (checker.TenantPolicy, error) {
	if !read.Valid() || caller != read.Target.Owner || read.Epoch != s.ModuleEpoch() {
		return checker.TenantPolicy{}, access.ErrDenied
	}
	current, policy, err := p.LifecycleTrialTarget(s, read.Session, at, read.Tenant, read.Target.App, read.Target.Service, read.Target.Instance, caller)
	if err != nil {
		return checker.TenantPolicy{}, err
	}
	if !current.Matches(read.Target) || current.NativeID != read.Target.NativeID {
		return checker.TenantPolicy{}, access.ErrDenied
	}
	return policy, nil
}
