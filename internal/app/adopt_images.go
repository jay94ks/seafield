// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// heldImages says which wanted images this node's engine holds. It only
// reads. An engine that cannot be read is an error, never "present". A standby
// node has no engine client of its own, so one is opened for the question.
func (r *Runtime) heldImages(ctx context.Context, wanted []api.ImageWanted) ([]api.ImageHeld, error) {
	docker := r.docker
	if docker == nil {
		if r.installation == nil {
			return nil, errors.New("this node has no engine to read")
		}
		c, err := engine.Open(ctx, r.installation.config.EngineEndpoint(), r.owner)
		if err != nil {
			return nil, fmt.Errorf("the engine cannot be read: %w", err)
		}
		defer c.Close()
		docker = c
	}
	// The image of each running Task container of another cluster, by key.
	old := map[string]string{}
	if slices.ContainsFunc(wanted, func(w api.ImageWanted) bool { return w.Task != "" }) {
		listed, err := docker.API.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", "org.sfc.kind=container")})
		if err != nil {
			return nil, fmt.Errorf("the engine cannot list its containers: %w", err)
		}
		for _, c := range listed.Items {
			if owner := c.Labels["org.sfc.owner"]; owner != "" && owner != r.owner {
				old[c.Labels["org.sfc.key"]] = c.ImageID
			}
		}
	}
	out := make([]api.ImageHeld, 0, len(wanted))
	for _, w := range wanted {
		if id := oldTaskImage(old, w.Task); id != "" {
			out = append(out, api.ImageHeld{Present: true, ID: id, Old: true})
			continue
		}
		got, err := docker.LocalImage(ctx, w.Ref)
		switch {
		case cerrdefs.IsNotFound(err):
			out = append(out, api.ImageHeld{})
		case err != nil:
			return nil, fmt.Errorf("the engine cannot be asked for %s: %w", w.Ref, err)
		default:
			id := got.ID
			if len(got.RepoDigests) != 0 {
				_, id, _ = strings.Cut(got.RepoDigests[0], "@")
			}
			out = append(out, api.ImageHeld{Present: true, ID: id})
		}
	}
	return out, nil
}

// oldTaskImage is the image of a container of task ("tenant/app/service") in
// old, which is keyed by Task key; a replica's key goes on after the service.
func oldTaskImage(old map[string]string, task string) string {
	if task == "" {
		return ""
	}
	want := "workload/task/" + task
	for _, key := range slices.Sorted(maps.Keys(old)) {
		if key == want || strings.HasPrefix(key, want+"/") {
			return old[key]
		}
	}
	return ""
}
