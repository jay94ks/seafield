// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

func TestSoftLabelsStayOutOfIdentity(t *testing.T) {
	base := map[string]string{"org.sfc.owner": "n"}
	soft := membudget.For(4<<30, 0, membudget.Budget{Swap: 1 << 30})
	got := withSoftLabels(base, soft)
	if got[labelMemoryHigh] == "" || got[labelMemorySwapHigh] == "" || len(base) != 1 {
		t.Fatal(got, base)
	}
	id := engine.Identity{Name: "c", Labels: map[string]string{"org.sfc.owner": "n"}}
	if !id.Matches("c", got) {
		t.Fatal("soft labels changed the identity match")
	}
	if got := withSoftLabels(nil, membudget.Soft{High: 5}); got[labelMemoryHigh] != "5" || len(got) != 1 {
		t.Fatal(got)
	}
}

func TestUnlimitedContainerGetsNoSoftLabels(t *testing.T) {
	// An unlimited container joins the workloads slice but has no memory.high
	// of its own; withSoftLabels is only called with a limit.
	if (membudget.For(0, 0, membudget.Budget{Swap: 1})) != (membudget.Soft{}) {
		t.Fatal("soft limits for no limit")
	}
	d := &DockerDriver{SoftMemory: func(uint64, uint64) (membudget.Soft, bool) { return membudget.Soft{}, true }}
	if _, ok := d.softMemory(0, 0); !ok {
		t.Fatal("an unlimited container is not placed in the workloads slice")
	}
	if _, ok := (&DockerDriver{}).softMemory(1<<30, 0); ok {
		t.Fatal("without the feature nothing changes")
	}
}

// A running container gets only the soft limits: memory.swap.max is never
// lowered, so one that already swapped more than the allowance is not killed.
func TestRunningContainerKeepsItsSwapBound(t *testing.T) {
	var sent []engine.RunningUpdate
	d := &DockerDriver{
		// Engine has no API: any ContainerUpdate would panic.
		Engine: &engine.Client{},
		SoftMemory: func(l, r uint64) (membudget.Soft, bool) {
			return membudget.For(l, r, membudget.Budget{Swap: 1 << 30}), true
		},
		soft: &softHold{held: map[string]time.Time{}},
		UpdateRunning: func(_ context.Context, _ string, u engine.RunningUpdate) (engine.RunningUpdateResult, error) {
			sent = append(sent, u)
			return engine.RunningUpdateResult{}, nil
		},
	}
	got := container.InspectResponse{ID: "c1", Config: &container.Config{Labels: map[string]string{}},
		// 4 GiB limit with the engine default swap bound of another 4 GiB, above the 1 GiB allowance.
		HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 4 << 30, MemorySwap: 8 << 30}}}
	if !swapAboveAllowance(d, got) {
		t.Fatal("a swap bound above the allowance is not reported")
	}
	if err := d.syncSoftContainer(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].MemoryHigh == nil || *sent[0].MemoryHigh != int64(4<<30-4<<30/8) {
		t.Fatalf("memory.high not sent: %+v", sent)
	}
	got.HostConfig.MemorySwap = 4<<30 + 1<<30
	if swapAboveAllowance(d, got) {
		t.Fatal("a swap bound at the allowance is reported")
	}
}

// systemd nests slices by name: a-b.slice is inside a.slice. A container's
// cgroup parent must not be the daemon slice or inside it, or node.yaml
// memory.daemons would cap workloads.
func sliceInside(child, parent string) bool {
	name := strings.TrimSuffix(child, ".slice")
	for {
		i := strings.LastIndexByte(name, '-')
		if i <= 0 {
			return false
		}
		name = name[:i]
		if name+".slice" == parent {
			return true
		}
	}
}

func TestWorkloadCgroupParentIsOutsideTheDaemonSlice(t *testing.T) {
	if WorkloadsSlice == DaemonsSlice || sliceInside(WorkloadsSlice, DaemonsSlice) || sliceInside(DaemonsSlice, WorkloadsSlice) {
		t.Fatalf("%s and %s nest", WorkloadsSlice, DaemonsSlice)
	}
	if !sliceInside("sfc-daemons-x.slice", DaemonsSlice) {
		t.Fatal("the nesting check does not see a child slice")
	}
	// The only place a container's parent is set is the workloads slice.
	err := filepath.WalkDir("..", func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if i := strings.Index(line, "CgroupParent ="); i >= 0 && strings.TrimSpace(line[i+len("CgroupParent ="):]) != "WorkloadsSlice" {
				t.Errorf("%s sets a container cgroup parent other than WorkloadsSlice: %s", path, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A kernel without the soft limit makes the engine create the container with a
// zero reservation (a warning only); that is not a difference to replace the
// container for, but a different non-zero value is.
func TestReservationSettled(t *testing.T) {
	for _, c := range []struct {
		got, want int64
		ok        bool
	}{{0, 0, true}, {64 << 20, 64 << 20, true}, {0, 64 << 20, true}, {32 << 20, 64 << 20, false}, {64 << 20, 0, false}} {
		if reservationSettled(c.got, c.want) != c.ok {
			t.Fatalf("reservationSettled(%d, %d) = %v", c.got, c.want, !c.ok)
		}
	}
}

func TestSliceDirNestsBySliceName(t *testing.T) {
	for slice, want := range map[string]string{
		"sfc.slice":           "/sys/fs/cgroup/sfc.slice",
		DaemonsSlice:          "/sys/fs/cgroup/sfc.slice/sfc-daemons.slice",
		WorkloadsSlice:        "/sys/fs/cgroup/sfc.slice/sfc-workloads.slice",
		"sfc-daemons-x.slice": "/sys/fs/cgroup/sfc.slice/sfc-daemons.slice/sfc-daemons-x.slice",
	} {
		if got := SliceDir(slice); got != want {
			t.Errorf("%s: %s, want %s", slice, got, want)
		}
	}
}
