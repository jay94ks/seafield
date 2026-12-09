// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// trialLifecycle runs a lifecycle script once against a Task of this node
// (`lifecycle-trial`, devel/proposals/lifecycle-js-quickjs.md 시험 실행). It
// writes nothing to Raft or to the Task's check records, and acts on no
// result: the caller only shows it. Probes run for real, inside the
// tenant's current policy, and the run shares the node's JavaScript budget.
func (r *Runtime) trialLifecycle(ctx context.Context, read control.LifecycleTrialRead, source []byte) (checker.TrialResult, error) {
	if !read.Valid() || read.Target.Owner != r.Identity.Public || len(r.Identity.Certificate.Certificate) == 0 {
		return checker.TrialResult{}, sfcp.ErrAdmission
	}
	policy, err := r.lifecycleTrialPermit(ctx, read)
	if err != nil {
		return checker.TrialResult{}, err
	}
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.workload == nil {
		return checker.TrialResult{}, sfcp.ErrAdmission
	}
	target := read.Target
	status, err := r.workload.Status(ctx, target.Instance)
	if err != nil || !status.Running || status.NativeID != target.NativeID || target.StartedAt != "" && status.StartedAt != target.StartedAt {
		return trialUnknown("task-not-running"), nil
	}
	var run [32]byte
	if _, err = rand.Read(run[:]); err != nil {
		return checker.TrialResult{}, err
	}
	digest := sha256.Sum256(source)
	boot := sha256.Sum256(r.Identity.Certificate.Certificate[0])
	request := contract.Request{Schema: contract.Schema, RunID: hex.EncodeToString(run[:]), Cluster: hex.EncodeToString(r.controlPolicy.Cluster[:]), Tenant: read.Tenant, App: target.App,
		Checker: checker.TrialChecker, SourceDigest: hex.EncodeToString(digest[:]), Phase: read.Phase, Parameters: read.Parameters,
		Targets:           []contract.Target{{Service: target.Service, TaskKey: target.Instance, NativeID: status.NativeID, Owner: r.Identity.Actor(), OwnerBoot: hex.EncodeToString(boot[:]), Generation: target.Generation, Revision: target.Revision, StartedAt: status.StartedAt}},
		DeadlineUnixMilli: time.Now().Add(time.Duration(policy.Execution.TimeoutMS) * time.Millisecond).UnixMilli()}
	if checker.ValidateRequest(request) != nil {
		return trialUnknown("invalid-check"), nil
	}
	// Each probe checks the trial again on this node's latest view: a
	// policy that dropped the capability, a revoked session or a replaced
	// Task stops it. No exec receipt is kept: a trial is never resumed.
	probe, err := r.workload.OpenServiceProbe(ctx, request, func(ctx context.Context, kind string, t contract.Target) error {
		if t.Service != target.Service || t.TaskKey != target.Instance {
			return checker.ErrContract
		}
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return err
		}
		current, err := r.controlPolicy.LifecycleTrialPermit(v.State, r.Identity.Public, read, time.Now().Unix())
		if err != nil {
			return err
		}
		if !slices.Contains(current.Execution.Capabilities, kind) {
			return checker.ErrReference
		}
		return nil
	})
	if err != nil {
		return checker.TrialResult{}, err
	}
	// A failed run is still a result to show (unknown with its reason, such
	// as check-busy or output-exceeded); only a probe left open is an error.
	out, _ := checker.RunTrial(ctx, source, request, policy, probe)
	if err = probe.Close(context.Background()); err != nil {
		return checker.TrialResult{}, err
	}
	return out, nil
}

func trialUnknown(reason string) checker.TrialResult {
	return checker.TrialResult{Result: contract.Result{Schema: contract.Schema, Status: contract.Unknown, Reason: reason}}
}

// lifecycleTrialPermit asks the app leader whether read may run now, then
// checks it again on this node at that index (as service calls do) and
// returns the tenant's current policy.
func (r *Runtime) lifecycleTrialPermit(ctx context.Context, read control.LifecycleTrialRead) (checker.TenantPolicy, error) {
	raw, err := json.Marshal(read)
	if err != nil {
		return checker.TenantPolicy{}, err
	}
	reply, err := r.appCall(ctx, "lifecycle-trial-permit", raw)
	if err != nil {
		return checker.TenantPolicy{}, err
	}
	index, err := schema.Decode[uint64](reply.Data)
	if err != nil || index == 0 || reply.Local || reply.RaftIndex == 0 || reply.CommandIndex < index {
		return checker.TenantPolicy{}, sfcp.ErrAdmission
	}
	view, err := r.Engine().ReadAtLeast(ctx, index)
	if err != nil {
		return checker.TenantPolicy{}, err
	}
	return r.controlPolicy.LifecycleTrialPermit(view.State, r.Identity.Public, read, time.Now().Unix())
}

func (r *Runtime) nodeReadLifecycleTrialPermit(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	read, cause := schema.Decode[control.LifecycleTrialRead](input)
	if err != nil || cause != nil || v.Local {
		return nil, sfcp.ErrAdmission
	}
	if _, err = r.controlPolicy.LifecycleTrialPermit(v.State, caller, read, time.Now().Unix()); err != nil {
		return nil, err
	}
	return json.Marshal(v.State.Index())
}
