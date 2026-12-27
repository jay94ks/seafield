// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

// A started node writes both slices' bounds, and writes them again after
// something reset them.
func TestStartedNodeKeepsTheSliceBounds(t *testing.T) {
	daemons, workloads, every := daemonSlicePath, slicePath, nodeMemoryEvery
	t.Cleanup(func() { daemonSlicePath, slicePath, nodeMemoryEvery = daemons, workloads, every })
	daemonSlicePath, slicePath, nodeMemoryEvery = t.TempDir(), t.TempDir(), 200*time.Millisecond
	reset := func() {
		for _, dir := range []string{daemonSlicePath, slicePath} {
			if err := os.WriteFile(filepath.Join(dir, "memory.high"), []byte("max\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	reset()
	root := t.TempDir()
	admin, err := identity.Create(filepath.Join(root, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	c := config.Node{Version: 1, Modules: map[string]config.Module{"network": {}, "workload": {}, "ingress": {}}}
	c.Node.ID, c.Node.Listen = "node-a", sfcptest.Port(t)
	c.Node.StateDir, c.Node.IdentityDir = filepath.Join(root, "state"), filepath.Join(root, "key")
	c.Memory.Daemons = "512MiB"
	if _, err = Initialize(t.Context(), c, admin.Public, "init-memory"); err != nil {
		t.Fatal(err)
	}
	r, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = r.InstallConfiguration(t.Context()); err != nil {
		t.Fatal(err)
	}
	host, _ := hostMemory()
	want := map[string]uint64{daemonSlicePath: 512 << 20, slicePath: membudget.Derive(host, membudget.Overrides{}).RAM}
	settled := func(step string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for dir, bytes := range want {
			for {
				got, _ := os.ReadFile(filepath.Join(dir, "memory.high"))
				if strings.TrimSpace(string(got)) == strconv.FormatUint(bytes, 10) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: memory.high %q, want %d (budget feature %v)", step, got, bytes, r.Engine().ClusterFeatures().List())
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}
	settled("start")
	reset()
	settled("after a reset")
	if m := r.daemonMemoryStatus(); m == nil || !m.Applied || m.High != 512<<20 {
		t.Fatalf("status %+v", m)
	}
}

func TestProtectedMemoryCountsThisNodesReservations(t *testing.T) {
	tasks := map[string]workload.ContainerSpec{
		"a": {Node: "n1", MemoryReservation: 100},
		"b": {Node: "n1", MemoryReservation: 20},
		"c": {Node: "n1"},
		"d": {Node: "n2", MemoryReservation: 7},
	}
	if got := protectedMemory(tasks, "n1"); got != 120 {
		t.Fatal(got)
	}
}
