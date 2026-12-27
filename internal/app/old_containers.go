// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/moby/moby/client"
)

// stopOldContainers stops the running containers of the app that the node's
// old cluster made (deployment's stop-old step): the engine label owner is one
// of the step's, the kind is container and the key names a Task of this app.
// Each is recorded before it is stopped. They are not removed and nothing
// starts them again. Running it again stops only what still runs.
func (r *Runtime) stopOldContainers(ctx context.Context, tenant, app string, step deployment.Step) error {
	var goal deployment.OldContainerStop
	if json.Unmarshal(step.Goal, &goal) != nil || len(goal.Owners) == 0 {
		return deployment.ErrInputs
	}
	if r.docker == nil || r.engineStopListDir == "" {
		return fmt.Errorf("stop old containers: this server has no engine or state directory")
	}
	prefix := "workload/task/" + tenant + "/" + app + "/"
	listed, err := r.docker.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", "org.sfc.kind=container")})
	if err != nil {
		return fmt.Errorf("stop old containers: list: %w", err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	for _, c := range listed.Items {
		owner, key := c.Labels["org.sfc.owner"], c.Labels["org.sfc.key"]
		if owner == r.owner || !slices.Contains(goal.Owners, owner) || c.Labels["org.sfc.kind"] != "container" || !strings.HasPrefix(key, prefix) {
			continue
		}
		if err = engine.RecordCutoverStop(r.engineStopListDir, c.ID, key); err != nil {
			wg.Wait()
			return fmt.Errorf("stop old containers: record %s before stopping it: %w", key, err)
		}
		logsub.Infof(logsub.Engine, "cutover: stopping the old container %.12s of %s", c.ID, key)
		wg.Add(1)
		go func(id, key string) {
			defer wg.Done()
			if _, err := r.docker.API.ContainerStop(ctx, id, client.ContainerStopOptions{}); err != nil {
				mu.Lock()
				failed = append(failed, fmt.Sprintf("%s: %v", key, err))
				mu.Unlock()
			}
		}(c.ID, key)
	}
	wg.Wait()
	if len(failed) != 0 {
		slices.Sort(failed)
		return fmt.Errorf("stop old containers: %s", strings.Join(failed, "; "))
	}
	return nil
}
