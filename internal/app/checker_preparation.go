// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func checkerProgramHash(p checker.TaskProgram) [32]byte {
	raw, _ := json.Marshal(p)
	return sha256.Sum256(raw)
}

func (r *Runtime) checkerTaskProgram(v cluster.View, b deployment.Binding, task deployment.ObjectRef) (*checker.TaskProgram, error) {
	program, _, err := r.checkerTaskProgramCatalog(v, b, task)
	return program, err
}

// The catalog belongs only to this immutable view. Reusing its verified
// decoding within one authority call never retains a grant across calls.
func (r *Runtime) checkerTaskProgramCatalog(v cluster.View, b deployment.Binding, task deployment.ObjectRef) (*checker.TaskProgram, checker.Catalog, error) {
	o := v.State.Object(task.Key)
	goal, err := schema.Decode[deployment.GoalCommand]([]byte(o.Value))
	if err != nil || !o.Present || o.Generation != task.Generation || o.Revision != task.Revision || goal.Kind != "task" || goal.Owner != r.Identity.Public {
		return nil, checker.Catalog{}, preparationError("task goal is missing, changed, not a task or not owned by this server")
	}
	service, err := schema.Decode[deployment.ComposeService](goal.Config)
	if err != nil || service.CheckLifecycleNeeds(b.Needs()) != nil {
		return nil, checker.Catalog{}, preparationError("task service lifecycle needs do not match its binding")
	}
	if service.LifecycleProgram == nil {
		return nil, checker.Catalog{}, nil
	}
	book, err := r.controlPolicy.Lifecycles(v.State)
	if err != nil || service.LifecycleProgram.ValidateCatalog(book) != nil {
		return nil, checker.Catalog{}, preparationError("task lifecycle program does not match the lifecycle catalog")
	}
	return service.LifecycleProgram, book, nil
}

func (r *Runtime) checkerPreparationView(ctx context.Context, b deployment.Binding, task deployment.ObjectRef) (cluster.View, error) {
	permit, err := r.appInputPermit(ctx, control.AppBindingRequest{Task: task, Digest: b.Digest()})
	if err != nil {
		return cluster.View{}, err
	}
	return r.Engine().ReadAtLeast(ctx, permit.CommandIndex)
}

// prepareAppCheckers fetches the Task's script sources to this server. There
// is nothing to build: the scripts run as JavaScript straight from the source.
func (r *Runtime) prepareAppCheckers(ctx context.Context, v cluster.View, b deployment.Binding, task deployment.ObjectRef) error {
	program, err := r.checkerTaskProgram(v, b, task)
	if err != nil || program == nil {
		return err
	}
	return r.prepareCheckerInputs(ctx, b, v.State.Index())
}

// preparationError is checker.ErrPreparation with the reason it stopped.
func preparationError(reason string) error {
	return fmt.Errorf("%w: %s", checker.ErrPreparation, reason)
}
