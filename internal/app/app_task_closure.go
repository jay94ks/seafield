// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
)

// CollectAppTaskClosure signs only an original, positively settled native
// removal. It never removes a Task or releases shared references by itself.
// Retirement/down submits the original removal; this collector also works
// after current activation permissions have been revoked.
func (r *Runtime) CollectAppTaskClosure(ctx context.Context, request control.AppBindingRequest) (deployment.Observation, deployment.Closure, error) {
	r.inputLife.RLock()
	defer r.inputLife.RUnlock()
	var stopped deployment.Observation
	var proof deployment.Closure
	if r.ctx.Err() != nil || r.workload == nil || r.activations == nil {
		return stopped, proof, fmt.Errorf("this server has no task adapter or activation store, or is stopping: %w", deployment.ErrInputs)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return stopped, proof, err
	}
	a, err := r.controlPolicy.Apps(v.State)
	if err != nil {
		return stopped, proof, err
	}
	b, ok := a.Binding(request.Task)
	source, found := a.BindingSource(request.Digest)
	if !ok || !found || b.Digest() != request.Digest || source.Task != request.Task || b.Needs().Use.NodeKey != r.Identity.Public {
		return stopped, proof, fmt.Errorf("binding of revision %d: found %t, source %t, on this server %t: %w", request.Task.Revision, ok, found, ok && b.Needs().Use.NodeKey == r.Identity.Public, deployment.ErrInputs)
	}
	var claim deployment.Claim
	abandoned := false
	if request.Carried {
		// The Task was updated in place and its binding never carried to
		// the new position: it closes against that newer claim.
		claim, ok = a.CarryingClaim(b.Needs().Use.Tenant, b.Needs().Use.App, request.Task)
	} else {
		claim, ok = a.Claim(b.Needs().Use.Tenant, b.Needs().Use.App, request.Task)
		// A generation a takeover left behind has its own claim.
		if inventory, found := a.Inventory(b.Needs().Use.Tenant, b.Needs().Use.App); found {
			if left, found := inventory.AbandonedClaim(request.Task); found {
				claim, ok, abandoned = left, true, true
			}
		}
	}
	stage := deployment.StageRecord{Key: claim.Step.Key, Command: &claim.Command, Result: &claim.Result, Observation: claim.Observation}
	if !ok || stage.Command == nil || stage.Result == nil || stage.Result.Code != state.Applied || stage.Result.Generation != request.Task.Generation || !request.Carried && stage.Result.Revision != request.Task.Revision || request.Carried && stage.Result.Revision <= request.Task.Revision {
		return stopped, proof, fmt.Errorf("claim of the task: found %t, generation %d revision %d, binding names generation %d revision %d: %w", ok, claim.Result.Generation, claim.Result.Revision, request.Task.Generation, request.Task.Revision, deployment.ErrInputs)
	}
	// A Task whose command committed but whose container this owner never
	// created (or never observed) has no native ID to carry forward. The
	// closure still needs Gone below; it names that absence explicitly.
	native := deployment.NeverObservedNative
	if stage.Observation != nil {
		native = stage.Observation.Native
	}
	// A surged original runs from its parked record while the new
	// generation holds the main one; it closes on that record alone.
	parked, err := r.parkedOriginal(request.Task.Key, request.Task.Generation)
	if err != nil {
		return stopped, proof, err
	}
	if parked {
		if gone, err := r.workload.ParkedGone(ctx, request.Task.Key, request.Task.Generation); err != nil || !gone {
			return stopped, proof, fmt.Errorf("parked record not proven gone (gone %t, %v): %w", gone, err, deployment.ErrInputs)
		}
	} else if abandoned {
		// A takeover left this generation behind: nothing runs it again, and
		// this server may never have got a command after it (or created its
		// container). Only the absence of its own generation counts.
		if gone, err := r.workload.GenerationGone(ctx, request.Task.Key, request.Task.Generation); err != nil || !gone {
			return stopped, proof, fmt.Errorf("abandoned generation not proven gone (gone %t, %v): %w", gone, err, deployment.ErrInputs)
		}
	} else if row, err := r.workload.View(request.Task.Key); err != nil {
		return stopped, proof, err
	} else if successor := row.State.Desired.Present && row.State.Desired.Generation > request.Task.Generation || row.State.Applied.Present && row.State.Applied.Generation > request.Task.Generation; successor {
		// A surged original whose parked record was already dropped once it
		// was gone (supersededGone): its successor holds the Task key, so
		// only the absence of the original's own generation counts (lab
		// 2026-12-02: the closure read the successor and refused forever).
		if gone, err := r.workload.GenerationGone(ctx, request.Task.Key, request.Task.Generation); err != nil || !gone {
			return stopped, proof, fmt.Errorf("generation under a successor not proven gone (gone %t, %v): %w", gone, err, deployment.ErrInputs)
		}
	} else {
		if row.State.Desired.Revision <= request.Task.Revision {
			return stopped, proof, fmt.Errorf("desired revision %d is not past the binding's %d: %w", row.State.Desired.Revision, request.Task.Revision, deployment.ErrInputs)
		}
		if gone, err := r.workload.Gone(ctx, request.Task.Key, row.State.Desired.Revision, request.Task.Generation); err != nil || !gone {
			return stopped, proof, fmt.Errorf("container not proven gone at desired revision %d (gone %t, %v): %w", row.State.Desired.Revision, gone, err, deployment.ErrInputs)
		}
	}
	if err = r.retireTaskCheckers(ctx, request.Task); err != nil {
		return stopped, proof, err
	}
	stopped, err = r.appObservation(control.AppView{Operation: deployment.OperationSummary{ID: source.Operation, Plan: source.Plan}}, stage, native, false)
	if err != nil {
		return stopped, proof, err
	}
	if request.Carried {
		// The closure names the binding's own position: the command and
		// revision its source was bound at.
		stopped.Command, stopped.Revision = source.Command, request.Task.Revision
	}
	stopped.Applied = false
	stopped.Stopped = true
	stopped.Gone = true
	stopped.Released = true
	stopped.Signature = ed25519.Sign(r.Identity.Private, deployment.ObservationBytes(stopped))
	request.At = time.Now().Unix()
	if _, err = r.controlPolicy.AppInputClosure(v.State, r.commandIdentity().Public, request, stopped); err != nil {
		return deployment.Observation{}, proof, fmt.Errorf("closure admission: %w", err)
	}
	if source.Inputs.Key != "" {
		proof, err = r.retireAppInputs(ctx, request, stopped)
		if err != nil {
			return deployment.Observation{}, deployment.Closure{}, fmt.Errorf("retiring the input files: %w", err)
		}
	}
	if socket := append(b.SocketGrants(), b.RetiringSocketGrants()...); len(socket) != 0 {
		// The sfev socket grants (current and still retiring) close here,
		// once the container is gone (checked above): the projection store
		// keeps only the file side of the binding and proves only that.
		if b.Needs().Use.NodeKey != r.Identity.Public || len(proof.Secrets)+len(socket) != len(b.Grants()) {
			return deployment.Observation{}, deployment.Closure{}, fmt.Errorf("socket grants: %d proven of %d: %w", len(proof.Secrets)+len(socket), len(b.Grants()), deployment.ErrInputs)
		}
		r.closeSecretSocket(source.Task.Key, "task closed")
		proof.Secrets = append(proof.Secrets, r.socketUseGone(socket)...)
	}
	for _, pin := range b.Pins() {
		if pin.Consumer.Remote() {
			// A remote consumer runs here: its Gone is the runner's, after
			// the task's container is gone and its mount released.
			key, valid := pin.Consumer.GoneKey()
			runner, ok := r.nativeOwner(key)
			if !valid || !ok || r.remoteMounts == nil {
				return deployment.Observation{}, deployment.Closure{}, deployment.ErrInputs
			}
			gone, err := r.remoteMounts.Gone(pin.Scope, pin.Consumer, runner.Identity.Private)
			if err != nil {
				return deployment.Observation{}, deployment.Closure{}, err
			}
			proof.Volumes = append(proof.Volumes, gone)
			continue
		}
		owner, ok := r.nativeOwner(pin.Consumer.Owner.Key)
		if !ok || owner.activations == nil {
			return deployment.Observation{}, deployment.Closure{}, deployment.ErrInputs
		}
		gone, err := owner.activations.ConsumerGone(ctx, pin.Scope, pin.Consumer, source.Task.Key, source.Task.Generation, owner.Identity.Private)
		if err != nil {
			return deployment.Observation{}, deployment.Closure{}, err
		}
		proof.Volumes = append(proof.Volumes, gone)
	}
	return stopped, proof, nil
}

// socketUseGone signs this node's proofs that it no longer serves grants
// over sfev.sock.
func (r *Runtime) socketUseGone(grants []secrets.Grant) []secrets.UseGone {
	out := make([]secrets.UseGone, 0, len(grants))
	for _, g := range grants {
		u := g.Use
		gone := secrets.UseGone{Purpose: u.Purpose, Cluster: r.controlPolicy.Cluster, Realm: g.Realm, Tenant: u.Tenant, App: u.App, Deployment: u.Deployment, Consumer: g.Consumer, Generation: g.Generation, NodeKey: r.Identity.Public, Selection: g.Selection, Lifetime: g.Lifetime, Stopped: true, MountsGone: true}
		gone.Signature = ed25519.Sign(r.Identity.Private, secrets.UseGoneBytes(gone))
		out = append(out, gone)
	}
	return out
}
