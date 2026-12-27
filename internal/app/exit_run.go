// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

const exitAskLimit = 4

// askExit asks the exit check of the ended generation of a Task what to do. It
// returns at once: done is false while the script runs, and the answer is
// taken by a later call with the same generation.
func (r *Runtime) askExit(ctx context.Context, key string, generation, revision uint64, facts contract.ExitFacts) (exitAnswer, bool) {
	r.exitAskOnce.Do(func() { r.exitAsks = newExitAsker(exitAskLimit, r.wakeModules) })
	asked := exitAsked{key, generation, revision}
	check, err := r.exitCheck(ctx, asked, facts)
	if err != nil {
		logsub.Changed(logsub.Engine, "exit-check/"+key, "exit check of %s cannot run: %v", key, err)
		return exitAnswer{Answer: exitNone, Reason: exitError}, true
	}
	return r.exitAsks.ask(r.ctx, asked, check)
}

// exitCheck is the run of the Task's exit check, or nil if it has none.
func (r *Runtime) exitCheck(ctx context.Context, asked exitAsked, facts contract.ExitFacts) (*exitCheckRun, error) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return nil, err
	}
	object := v.State.Object(asked.Key)
	goal, err := schema.Decode[deployment.GoalCommand]([]byte(object.Value))
	if err != nil || !object.Present || object.Generation != asked.Generation || object.Revision != asked.Revision || goal.Kind != "task" || goal.Owner != r.Identity.Public && !r.resourceCaller(ctx, r.commandIdentity().Public, goal.Owner) {
		return nil, errors.New("the task changed or is not this server's")
	}
	declared, err := schema.Decode[deployment.ComposeService](goal.Config)
	if err != nil {
		return nil, err
	}
	program := declared.LifecycleProgram
	if program == nil || program.Exit == nil {
		return nil, nil
	}
	check := *program.Exit
	tenant, app, _, ok := control.ExitTaskScope(asked.Key)
	if !ok || tenant != program.Tenant || len(r.Identity.Certificate.Certificate) == 0 {
		return nil, errors.New("not a task of an app")
	}
	book, err := r.controlPolicy.Lifecycles(v.State)
	if err != nil {
		return nil, err
	}
	current, found := book.Policy(tenant, 0)
	fact, known := program.Sources[check.Script]
	if !found || !current.Enabled || !known || !current.AllowsSource(fact) || r.checkers.sources == nil {
		return nil, errors.New("the tenant's policy does not run this script")
	}
	target, err := r.workload.ProbeTarget(ctx, asked.Key, asked.Generation, asked.Revision)
	if err != nil {
		return nil, err
	}
	source, err := program.CheckSourceDigest(check)
	if err != nil {
		return nil, err
	}
	apps, err := r.controlPolicy.Apps(v.State)
	if err != nil {
		return nil, err
	}
	e, ok := apps.Execution(tenant, app)
	if !ok {
		return nil, errors.New("no app " + app)
	}
	boot := sha256.Sum256(r.Identity.Certificate.Certificate[0])
	var run [32]byte
	if _, err := rand.Read(run[:]); err != nil {
		return nil, err
	}
	timeout := time.Duration(min(check.Timing.TimeoutMS, current.Execution.TimeoutMS)) * time.Millisecond
	request := contract.Request{Schema: contract.Schema, RunID: hex.EncodeToString(run[:]), Cluster: hex.EncodeToString(program.Cluster[:]),
		Tenant: tenant, App: app, Checker: check.ID, SourceDigest: hex.EncodeToString(source[:]), Phase: contract.Exit, Exit: &facts,
		Parameters: check.Parameters, DeadlineUnixMilli: time.Now().Add(timeout).UnixMilli(),
		Targets: []contract.Target{{Service: program.Service, TaskKey: asked.Key, Generation: asked.Generation, Revision: asked.Revision,
			Owner: r.Identity.Actor(), OwnerBoot: hex.EncodeToString(boot[:]), NativeID: target.Status.NativeID, StartedAt: target.Status.StartedAt}}}
	if err := checker.ValidateRequest(request); err != nil {
		return nil, err
	}
	probe := &exitProbe{app: app, ended: exitTaskRef{Key: asked.Key, Generation: asked.Generation}, networks: deployment.TaskNetworks(e.Steps(), asked.Key),
		targets: func(ctx context.Context, app, service string) ([]exitTarget, error) {
			v, err := r.Engine().Read(ctx, false)
			if err != nil {
				return nil, err
			}
			return r.exitTargets(v, tenant, app, service)
		},
		look: r.exitLook, connect: r.askExitConnect}
	// The script runs only while the Task is still the one that was asked
	// about and the policy it was admitted with still holds.
	authorize := func(ctx context.Context) error {
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return err
		}
		now := v.State.Object(asked.Key)
		book, err := r.controlPolicy.Lifecycles(v.State)
		if err != nil {
			return err
		}
		latest, found := book.Policy(tenant, 0)
		if now.Generation != asked.Generation || now.Revision != asked.Revision || !found || latest.Revision != current.Revision {
			return checker.ErrStale
		}
		return nil
	}
	policy := program.Policy.Clone()
	policy.Execution.MemoryBytes = min(policy.Execution.MemoryBytes, current.Execution.MemoryBytes)
	policy.Execution.OutputBytes = min(policy.Execution.OutputBytes, current.Execution.OutputBytes)
	policy.Execution.ProbeBytes = min(policy.Execution.ProbeBytes, current.Execution.ProbeBytes)
	return &exitCheckRun{Timeout: timeout, Interval: time.Duration(check.Timing.IntervalMS) * time.Millisecond,
		Run: func(ctx context.Context) (contract.Result, exitSeen, error) {
			guard, err := checker.GuardProbe(ctx, request, current, probe)
			if err == nil {
				guard, err = checker.GuardProbe(ctx, request, program.Policy, guard)
			}
			if err != nil {
				return contract.Result{}, exitSeen{}, err
			}
			result, err := r.checkers.sources.RunScript(ctx, fact.Descriptor(), policy, request, guard, authorize, nil)
			return result, probe.outcome(), err
		}}, nil
}
