// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
)

// softRetry is how long a container whose soft limits could not change is
// left alone: a failed update keeps the container running as it is.
const softRetry = 10 * time.Minute

// SoftMemoryReport is the outcome of one SyncSoftMemory pass.
type SoftMemoryReport struct {
	// Outside names the containers that run outside the workloads slice
	// (made before the feature): a redeploy moves them in.
	Outside []string
	// SwapAboveAllowance names the containers whose swap bound is still above
	// the allowance (made before the feature); a redeploy lowers it.
	SwapAboveAllowance []string
	// Failed holds why a container's limits did not change; it keeps running.
	Failed map[string]string
}

// SyncSoftMemory brings the running containers this node owns to the soft
// limits of their memory limit, in place (no restart): memory.high and
// memory.swap.high through sfed purpose 41. They only throttle. It never
// lowers memory.swap.max of a running container: one that already uses more
// swap than the new bound could not swap out any more and would be killed at
// memory.max, so the new bound takes effect when the container is replaced.
// A container whose update fails keeps running and is tried again later.
func (m *Manager) SyncSoftMemory(ctx context.Context, owner string) (SoftMemoryReport, error) {
	return m.driver.syncSoftMemory(ctx, owner)
}

func (d *DockerDriver) syncSoftMemory(ctx context.Context, owner string) (SoftMemoryReport, error) {
	out := SoftMemoryReport{Failed: map[string]string{}}
	if d.SoftMemory == nil || d.soft == nil || d.Engine == nil || d.Engine.API == nil {
		return out, nil
	}
	listed, err := d.Engine.API.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", "org.sfc.owner="+owner)})
	if err != nil {
		return out, err
	}
	for _, item := range listed.Items {
		got, err := d.Engine.ContainerInspect(ctx, item.ID)
		if err != nil || got.Container.HostConfig == nil || got.Container.Config == nil {
			continue
		}
		name := strings.TrimPrefix(got.Container.Name, "/")
		if got.Container.HostConfig.CgroupParent != WorkloadsSlice {
			out.Outside = append(out.Outside, name)
		}
		if swapAboveAllowance(d, got.Container) {
			out.SwapAboveAllowance = append(out.SwapAboveAllowance, name)
		}
		if err := d.syncSoftContainer(ctx, got.Container); err != nil {
			out.Failed[name] = err.Error()
		}
	}
	slices.Sort(out.Outside)
	slices.Sort(out.SwapAboveAllowance)
	return out, nil
}

func (d *DockerDriver) syncSoftContainer(ctx context.Context, got container.InspectResponse) error {
	limit := got.HostConfig.Memory
	soft, ok := d.softMemory(limit, got.HostConfig.MemoryReservation)
	if !ok || limit <= 0 {
		return nil
	}
	d.soft.mu.Lock()
	until, held := d.soft.held[got.ID]
	d.soft.mu.Unlock()
	if held && time.Now().Before(until) {
		return nil
	}
	fail := func(err error) error {
		d.soft.mu.Lock()
		d.soft.held[got.ID] = time.Now().Add(softRetry)
		d.soft.mu.Unlock()
		return err
	}
	high, swapHigh := int64(soft.High), int64(soft.SwapHigh)
	u := engine.RunningUpdate{}
	if soft.High > 0 && got.Config.Labels[labelMemoryHigh] != strconv.FormatUint(soft.High, 10) {
		u.MemoryHigh = &high
	}
	if soft.SwapHigh > 0 && got.Config.Labels[labelMemorySwapHigh] != strconv.FormatUint(soft.SwapHigh, 10) {
		u.MemorySwapHigh = &swapHigh
	}
	if u.MemoryHigh == nil && u.MemorySwapHigh == nil {
		return nil
	}
	update := d.UpdateRunning
	if update == nil {
		update = d.Engine.UpdateRunning
	}
	if _, err := update(ctx, got.ID, u); err != nil {
		return fail(fmt.Errorf("memory.high: %w", err))
	}
	return nil
}

// swapAboveAllowance reports a limited container whose swap bound (memory-swap
// minus memory) is larger than the allowance its limit now has.
func swapAboveAllowance(d *DockerDriver, got container.InspectResponse) bool {
	limit := got.HostConfig.Memory
	soft, ok := d.softMemory(limit, got.HostConfig.MemoryReservation)
	if !ok || limit <= 0 {
		return false
	}
	if got.HostConfig.MemorySwap < 0 {
		return true // unlimited swap
	}
	return got.HostConfig.MemorySwap-limit > int64(soft.Swap)
}
