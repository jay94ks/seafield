// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
)

// imageSteps is what fetchNodeImages reads of a deploy.
type imageSteps interface {
	Steps() []deployment.Step
	Stage(string) (deployment.StageRecord, bool)
	TaskImageFor(ref, local string) (deployment.TaskImage, string, string)
}

// taskImageRef is the image a Task step of this deploy runs on this node:
// a digest reference, or "" when the deploy took this node's own copy of a
// tag, which the engine holds already.
func (r *Runtime) taskImageRef(tenant string, e imageSteps, task deployment.Step) (string, error) {
	var service deployment.ComposeService
	if json.Unmarshal(task.Goal, &service) != nil {
		return "", deployment.ErrInputs
	}
	if pinned, err := access.PinImage(service.Image); err == nil {
		return pinned.Reference, nil
	}
	if task.Pinned != "" {
		return task.Pinned, nil
	}
	tag, ok := deployment.TagReference(service.Image)
	if !ok {
		return "", fmt.Errorf("%s: not a reference this server can read", service.Image)
	}
	local, _ := r.imageTags.Get(tenant, tag)
	image, _, failure := e.TaskImageFor(service.Image, local)
	switch {
	case failure != "":
		return "", fmt.Errorf("%s: %s", service.Image, failure)
	case image.Source != "":
		return "", nil
	case image.Digest == "":
		return "", fmt.Errorf("%s: no digest is chosen for it", service.Image)
	}
	return image.Digest, nil
}

// holdImage has this node's engine hold ref, pulling it when it is missing.
// The pull signs in as the Task's binding source; without one, or when its
// login cannot be had, it takes no credential.
func (r *Runtime) holdImage(ctx context.Context, apps control.Apps, source *deployment.ObjectRef, ref string) (pulled bool, err error) {
	if _, err = r.docker.LocalImage(ctx, ref); err == nil {
		return false, nil
	}
	var auth engine.RegistryAuth
	var authErr error
	if source != nil {
		if b, bound := apps.Binding(*source); bound {
			auth, authErr = r.appRegistryImageAuth(ctx, *source, b.Digest(), ref)
		}
	}
	if _, err = r.docker.ImageWithAuth(ctx, ref, true, auth); err != nil {
		return false, errors.Join(err, authErr)
	}
	return true, nil
}

// fetchNodeImages confirms that this node's engine holds the image of every
// Task the plan puts here (deployment's fetch-images step), pulling one that
// is missing. Any image it cannot get fails the step, so nothing old is
// stopped.
func (r *Runtime) fetchNodeImages(ctx context.Context, apps control.Apps, app control.AppView, e imageSteps, step deployment.Step) error {
	if r.docker == nil {
		return fmt.Errorf("confirm images: this server has no engine")
	}
	for _, task := range e.Steps() {
		if task.Kind != "task" || task.Node != step.Node {
			continue
		}
		ref, err := r.taskImageRef(app.Tenant, e, task)
		if err != nil {
			return fmt.Errorf("confirm images: %w", err)
		}
		if ref == "" {
			continue
		}
		var source *deployment.ObjectRef
		if stage, ok := e.Stage(task.Key); ok && stage.Result != nil {
			source = &deployment.ObjectRef{Key: task.Key, Generation: stage.Result.Generation, Revision: stage.Result.Revision}
		}
		if _, err := r.holdImage(ctx, apps, source, ref); err != nil {
			return fmt.Errorf("confirm images: this server cannot get %s, so the old containers keep running: %w", ref, err)
		}
	}
	return nil
}
