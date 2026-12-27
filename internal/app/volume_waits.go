//go:build linux

// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// volumeWaits lists this server's running tasks on a disk that was taken
// out, or is back and waits for a restart, and its registrations of a folder
// that is not there.
func (r *Runtime) volumeWaits(ctx context.Context) []observability.VolumeWait {
	r.mu.RLock()
	rows := slices.Clone(r.missingFolders)
	r.mu.RUnlock()
	return reportableVolumeWaits(append(rows, r.diskTaskWaits(ctx)...))
}

// reportableVolumeWaits is rows as a report takes them.
func reportableVolumeWaits(rows []observability.VolumeWait) []observability.VolumeWait {
	rows = slices.DeleteFunc(rows, func(w observability.VolumeWait) bool { return !w.Valid() })
	slices.SortFunc(rows, observability.CompareVolumeWaits)
	rows = slices.CompactFunc(rows, func(a, b observability.VolumeWait) bool { return observability.CompareVolumeWaits(a, b) == 0 })
	return rows[:min(len(rows), observability.MaxVolumeWaits)]
}

func (r *Runtime) diskTaskWaits(ctx context.Context) []observability.VolumeWait {
	if r.fixedVolumes == nil || r.docker == nil {
		return nil
	}
	waits := r.fixedVolumes.DiskWaits(ctx)
	if len(waits) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	listed, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil
	}
	return volumeWaitRows(waits, listed.Items)
}

func volumeWaitRows(waits []volumes.DiskWait, running []container.Summary) []observability.VolumeWait {
	var out []observability.VolumeWait
	for _, c := range running {
		// org.sfc.key of an app task: workload/task/<tenant>/<app>/<task>.
		parts := strings.SplitN(c.Labels["org.sfc.key"], "/", 5)
		if len(parts) != 5 || parts[0] != "workload" || parts[1] != "task" {
			continue
		}
		for _, w := range waits {
			uses := slices.ContainsFunc(c.Mounts, func(m container.MountPoint) bool {
				return m.Type == mount.TypeVolume && m.Name == w.Name || m.Type == mount.TypeBind && filepath.Clean(m.Source) == w.Source
			})
			if !uses || w.Scope.Tenant != parts[2] {
				continue
			}
			code := observability.VolumeRemoved
			if w.Back {
				code = observability.VolumeBack
			}
			out = append(out, observability.VolumeWait{Tenant: parts[2], App: parts[3], Task: parts[4], Volume: w.Scope.ID, Code: code})
		}
	}
	slices.SortFunc(out, observability.CompareVolumeWaits)
	out = slices.CompactFunc(out, func(a, b observability.VolumeWait) bool { return observability.CompareVolumeWaits(a, b) == 0 })
	return out[:min(len(out), observability.MaxVolumeWaits)]
}
