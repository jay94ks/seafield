// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"
)

// prefetchPlannedImage pulls, before a Task's original is stopped, the image
// the active deploy plans for the same Task on this server
// (devel/design/zero-downtime-apply.md Z3). A stop-first replacement then
// spends its outage starting the new container, not downloading its image.
// It is best effort: any failure leaves the Task's own preparation, after
// the stop, to pull and report as before. Each image is tried once per run.
func (r *Runtime) prefetchPlannedImage(ctx context.Context, apps control.Apps, app control.AppView, original deployment.Claim) {
	if r.docker == nil {
		return
	}
	e, active := apps.Execution(app.Tenant, app.App)
	if !active {
		return
	}
	ref := ""
	for _, step := range e.Steps() {
		if step.Kind != "task" || step.Key != original.Step.Key || step.Owner != r.Identity.Public {
			continue
		}
		var service deployment.ComposeService
		if json.Unmarshal(step.Goal, &service) != nil {
			return
		}
		if pinned, err := access.PinImage(service.Image); err == nil {
			ref = pinned.Reference
		} else if tag, ok := deployment.TagReference(service.Image); ok {
			local, _ := r.imageTags.Get(app.Tenant, tag)
			image, _, failure := e.TaskImageFor(service.Image, local)
			if failure == "" && image.Source == "" {
				ref = image.Digest
			}
		}
	}
	if ref == "" {
		return
	}
	if _, tried := r.prefetched.LoadOrStore(original.Step.Key+"\x00"+ref, true); tried {
		return
	}
	if _, err := r.docker.LocalImage(ctx, ref); err == nil {
		return
	}
	source := deployment.ObjectRef{Key: original.Step.Key, Generation: original.Result.Generation, Revision: original.Result.Revision}
	b, bound := apps.Binding(source)
	if !bound {
		return
	}
	auth, err := r.appRegistryImageAuth(ctx, source, b.Digest(), ref)
	if err == nil {
		_, err = r.docker.ImageWithAuth(ctx, ref, true, auth)
	}
	if err != nil {
		logsub.Infof(logsub.Engine, "app task %s: preparing image %s before stopping it: %v (it is pulled after the stop instead)", original.Step.Key, ref, err)
		return
	}
	logsub.Infof(logsub.Engine, "app task %s: image %s is ready before stopping it", original.Step.Key, ref)
}
