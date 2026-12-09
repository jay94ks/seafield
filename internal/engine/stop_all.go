// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/moby/moby/client"
)

// StopAllContainers stops every running container of the engine at this
// endpoint, in parallel, and says how many stopped and which of them sfcd
// made (they carry the org.sfc.owner label). sfcd engine-stop uses it
// before the engine goes down; it needs no owner.
func StopAllContainers(endpoint string, timeout time.Duration) (int, []string, error) {
	api, err := client.New(client.WithHost(endpoint), client.WithAPIVersionNegotiation(), client.WithTimeout(timeout+15*time.Second))
	if err != nil {
		return 0, nil, err
	}
	defer api.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout+30*time.Second)
	defer cancel()
	listed, err := api.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return 0, nil, err
	}
	secs := int(timeout / time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	n := 0
	var owned []string
	for _, it := range listed.Items {
		wg.Add(1)
		go func(id string, ours bool) {
			defer wg.Done()
			if _, err := api.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &secs}); err == nil {
				mu.Lock()
				n++
				if ours {
					owned = append(owned, id)
				}
				mu.Unlock()
			}
		}(it.ID, it.Labels["org.sfc.owner"] != "")
	}
	wg.Wait()
	sort.Strings(owned)
	return n, owned, nil
}
