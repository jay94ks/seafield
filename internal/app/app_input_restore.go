// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/secrets"
)

// restoreAttemptLimit bounds one binding's read and write; restoreRetry is
// the earliest a binding is tried again.
const (
	restoreAttemptLimit = 10 * time.Second
	restoreRetry        = 30 * time.Second
)

// inputRestore runs one round of restores at a time, beside the caller.
type inputRestore struct {
	running atomic.Bool
	// next is when each binding may be tried again; only the running round
	// reads and writes it.
	next map[[32]byte]time.Time
}

type lostInput struct {
	digest [32]byte
	run    func(context.Context)
}

// start runs the due entries of lost in the background and returns at once.
// While an earlier round runs it does nothing.
func (q *inputRestore) start(ctx context.Context, wg *sync.WaitGroup, lost []lostInput) {
	if len(lost) == 0 || !q.running.CompareAndSwap(false, true) {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer q.running.Store(false)
		if q.next == nil {
			q.next = map[[32]byte]time.Time{}
		}
		for _, l := range lost {
			if ctx.Err() != nil {
				return
			}
			if time.Now().Before(q.next[l.digest]) {
				continue
			}
			attempt, cancel := context.WithTimeout(ctx, restoreAttemptLimit)
			l.run(attempt)
			cancel()
			q.next[l.digest] = time.Now().Add(restoreRetry)
		}
	}()
}

// restoreLostInputs writes again, after a reboot, the values of every kept
// generation no inputs step writes: the originals a running deploy still
// keeps, and the current generation of a Task the deploy has not reached yet.
// Nothing waits for it: it runs beside the caller, a value
// that cannot be read is logged with its reason, and the original still stops
// without it.
func (r *Runtime) restoreLostInputs(v cluster.View, apps control.Apps) {
	if r.installation == nil {
		return
	}
	store, err := r.appProjectionStore()
	if err != nil {
		return
	}
	var lost []lostInput
	works := appWorkloads(apps, r.Identity.Public)
	for _, b := range store.Lost() {
		key, generation := deployment.TaskOf(b), b.Needs().Generation
		if o := v.State.Object(key); !o.Present || writtenByStep(works, v.State.Object, key, generation) {
			continue
		}
		task, _, held := apps.GenerationBinding(key, generation)
		lost = append(lost, lostInput{b.Digest(), func(ctx context.Context) {
			subject := fmt.Sprintf("input-restore/%s/%d", key, generation)
			err := errors.New("the cluster no longer holds its binding")
			if held {
				err = r.restoreInputs(ctx, store, task, b)
			}
			if err != nil {
				logsub.Changed(logsub.Engine, subject, "task %s generation %d: its values went with the reboot and are not written again: %v", key, generation, err)
				return
			}
			logsub.Changed(logsub.Engine, subject, "task %s generation %d: its values are written again after the reboot", key, generation)
		}})
	}
	r.restore.start(r.ctx, &r.wg, lost)
}

// writtenByStep reports whether an inputs step of works writes generation of
// the Task key: one is applied for it and the inputs object is of that
// generation.
func writtenByStep(works []appWorkload, object func(string) state.Object, key string, generation uint64) bool {
	for _, w := range works {
		if w.step.Kind == "inputs" && strings.Replace(w.step.Key, "workload/inputs/", "workload/task/", 1) == key && object(w.step.Key).Generation == generation {
			return true
		}
	}
	return false
}

func (r *Runtime) restoreInputs(ctx context.Context, store *deployment.ProjectionStore, task deployment.ObjectRef, b deployment.Binding) error {
	request := control.AppBindingRequest{Task: task, Digest: b.Digest(), At: time.Now().Unix()}
	raw, _ := json.Marshal(request)
	reply, err := r.appCall(ctx, "app-restore-permit", raw)
	if err != nil {
		return err
	}
	permit, err := schema.Decode[control.AppBindingPermit](reply.Data)
	if err != nil || permit.Task != task || permit.ReadSet == ([32]byte{}) || permit.CommandIndex == 0 {
		return deployment.ErrInputs
	}
	view, err := r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	reads, err := r.controlPolicy.AppRestoreReads(view.State, r.commandIdentity().Public, request, permit)
	if err != nil {
		return err
	}
	var values []deployment.Fetched
	defer func() {
		for _, v := range values {
			for _, data := range v.Value.Values {
				clear(data)
			}
		}
	}()
	seen := map[string]bool{}
	for _, read := range reads {
		for _, leaf := range read.Plan.Leaves {
			id := read.Realm + "/" + leaf.Secret
			if seen[id] {
				continue
			}
			seen[id] = true
			profile, ok := leafProvider(read.Profiles, leaf)
			if !ok {
				return secrets.ErrProvider
			}
			fetch := control.AppInputFetch{Schema: 1, Consumer: r.commandIdentity().Public, Binding: request, ReadSet: permit.ReadSet, MinimumIndex: permit.CommandIndex, Realm: read.Realm, Secret: leaf.Secret, Restore: true}
			value, err := r.fetchAppInputLeaf(ctx, fetch, profile)
			if err != nil {
				return fmt.Errorf("read %s: %w", id, err)
			}
			values = append(values, deployment.Fetched{Realm: read.Realm, Value: value})
		}
	}
	stage, err := r.controlPolicy.MaterializeRestoredInputs(view.State, r.commandIdentity().Public, request, permit, values, maxAppInputBytes)
	if err != nil {
		return fmt.Errorf("materialize: %w", err)
	}
	defer stage.Destroy()
	return store.Restore(b, stage)
}
