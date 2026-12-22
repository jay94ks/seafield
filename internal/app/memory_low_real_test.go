// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/workload"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// A container created with HostConfig.MemoryReservation has that value as its
// cgroup's memory.low on a real engine (cgroup v2), inside sfc-workloads.slice,
// and an in-place update moves it. It runs only where a real engine is
// reachable (SFC_TEST_REAL_ENGINE=1, DOCKER_HOST, root, and SFC_TEST_REAL_IMAGE
// naming a local image that stays up for a minute, e.g. a pause image); the
// 2-node CI harness sets them.
func TestRealMemoryLowFollowsReservation(t *testing.T) {
	image := os.Getenv("SFC_TEST_REAL_IMAGE")
	if os.Getenv("SFC_TEST_REAL_ENGINE") != "1" || image == "" || os.Geteuid() != 0 {
		t.Skip("needs a real engine (SFC_TEST_REAL_ENGINE=1, SFC_TEST_REAL_IMAGE, root)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	api, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	pull, err := api.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		t.Fatal("pull:", err)
	}
	if err = pull.Wait(ctx); err != nil {
		t.Fatal("pull:", err)
	}
	host := &container.HostConfig{Resources: container.Resources{Memory: 64 << 20, MemoryReservation: 16 << 20, CgroupParent: workload.WorkloadsSlice}}
	created, err := api.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: image}, HostConfig: host})
	if err != nil {
		t.Fatal("create:", err)
	}
	defer api.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true})
	if _, err = api.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal("start:", err)
	}
	low := func() uint64 {
		t.Helper()
		got, err := api.ContainerInspect(ctx, created.ID, client.ContainerInspectOptions{})
		if err != nil || got.Container.State == nil || got.Container.State.Pid == 0 {
			t.Fatal("inspect:", err)
		}
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", got.Container.State.Pid))
		if err != nil {
			t.Fatal(err)
		}
		path := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "0::"))
		if !strings.Contains(path, workload.WorkloadsSlice) {
			t.Fatalf("the container is not in %s: %s", workload.WorkloadsSlice, path)
		}
		v, err := os.ReadFile("/sys/fs/cgroup" + path + "/memory.low")
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.ParseUint(strings.TrimSpace(string(v)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := low(); got != 16<<20 {
		t.Fatalf("memory.low = %d, want the reservation %d", got, 16<<20)
	}
	raised := container.Resources{Memory: 64 << 20, MemoryReservation: 32 << 20, MemorySwap: 128 << 20}
	if _, err = api.ContainerUpdate(ctx, created.ID, client.ContainerUpdateOptions{Resources: &raised}); err != nil {
		t.Fatal("in-place update:", err)
	}
	if got := low(); got != 32<<20 {
		t.Fatalf("memory.low after the in-place update = %d, want %d", got, 32<<20)
	}
}
