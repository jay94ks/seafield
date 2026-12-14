// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// Memory evidence stays on the node (production OOM on jay2-jay4,
// 2026-12-12): when sfcd's Go heap in use crosses a step it writes a heap
// profile and a goroutine profile to <state>/profiles, so the next memory
// incident leaves something to read. The files are copied by hand (SSH);
// nothing goes over the network and the diagnostics bundle is unchanged.
const (
	memoryProfileFirst = 1 << 30   // first profile at 1 GiB in use
	memoryProfileStep  = 512 << 20 // then each further 512 MiB
	memoryProfileEvery = 5 * time.Minute
	memoryProfileKeep  = 6 // newest files kept
	memoryProfileTick  = 15 * time.Second
)

// memoryProfileGate decides when a profile is due. Reaching a step while a
// profile was written less than memoryProfileEvery ago waits, without moving
// the step. A heap that falls back under the first step starts over.
type memoryProfileGate struct {
	next uint64
	last time.Time
}

func (g *memoryProfileGate) due(inUse uint64, now time.Time) bool {
	if inUse < memoryProfileFirst {
		g.next = 0
		return false
	}
	if g.next == 0 {
		g.next = memoryProfileFirst
	}
	if inUse < g.next || !g.last.IsZero() && now.Sub(g.last) < memoryProfileEvery {
		return false
	}
	g.next = memoryProfileFirst + ((inUse-memoryProfileFirst)/memoryProfileStep+1)*memoryProfileStep
	g.last = now
	return true
}

func heapInUse() uint64 {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(sample)
	if sample[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return sample[0].Value.Uint64()
}

func (r *Runtime) memoryProfileLoop(dir string) {
	var gate memoryProfileGate
	r.goLoop("memory-profiles", memoryProfileTick, nil, loopAfterTick, func() {
		inUse := heapInUse()
		now := time.Now()
		if !gate.due(inUse, now) {
			return
		}
		paths, err := writeMemoryProfiles(dir, now)
		if err != nil {
			logsub.Warnf(logsub.Diag, "memory profile: heap in use %d MiB, could not write to %s: %v", inUse>>20, dir, err)
			return
		}
		logsub.Warnf(logsub.Diag, "memory profile: heap in use %d MiB, wrote %s", inUse>>20, strings.Join(paths, " "))
	})
}

// writeMemoryProfiles writes the heap and goroutine profiles named by now
// into dir and keeps only the newest memoryProfileKeep files there.
func writeMemoryProfiles(dir string, now time.Time) ([]string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	stamp := now.UTC().Format("20060102T150405Z")
	var paths []string
	for _, name := range []string{"heap", "goroutine"} {
		path := filepath.Join(dir, name+"-"+stamp+".pb.gz")
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return paths, err
		}
		err = pprof.Lookup(name).WriteTo(f, 0)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
			return paths, err
		}
		paths = append(paths, path)
	}
	return paths, pruneMemoryProfiles(dir)
}

// pruneMemoryProfiles removes all but the newest memoryProfileKeep profile
// files (names carry their time, so name order is time order per kind).
func pruneMemoryProfiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type file struct{ name, stamp string }
	var files []file
	for _, e := range entries {
		kind, stamp, ok := strings.Cut(strings.TrimSuffix(e.Name(), ".pb.gz"), "-")
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".pb.gz") || !ok || kind != "heap" && kind != "goroutine" {
			continue
		}
		files = append(files, file{e.Name(), stamp})
	}
	slices.SortFunc(files, func(a, b file) int {
		if c := strings.Compare(b.stamp, a.stamp); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	for i := memoryProfileKeep; i < len(files); i++ {
		if err := os.Remove(filepath.Join(dir, files[i].name)); err != nil {
			return err
		}
	}
	return nil
}

// writeDiagnosticHeap writes the heap profile a diagnostics read took to dir,
// beside the automatic ones and under the same keep count, and returns its
// path. The name carries a "diag" marker after the time: heap-<time>-diag.pb.gz.
func writeDiagnosticHeap(dir string, now time.Time, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "heap-"+now.UTC().Format("20060102T150405Z")+"-diag.pb.gz")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, pruneMemoryProfiles(dir)
}

// cpuProfileKeep is how many CPU profiles of diagnostics reads stay on disk;
// they are kept apart from the heap and goroutine files so a CPU capture never
// pushes a memory profile out.
const cpuProfileKeep = 3

// writeDiagnosticCPU writes the CPU profile a diagnostics read took to dir
// (cpu-<time>-diag.pb.gz) and keeps the newest cpuProfileKeep of them.
func writeDiagnosticCPU(dir string, now time.Time, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "cpu-"+now.UTC().Format("20060102T150405Z")+"-diag.pb.gz")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := pruneCPUProfiles(dir); err != nil {
		// The file exists: the caller still reports its path.
		logsub.Warnf(logsub.Diag, "cpu profile: could not prune old profiles in %s: %v", dir, err)
	}
	return path, nil
}

func pruneCPUProfiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), "cpu-") && strings.HasSuffix(e.Name(), "-diag.pb.gz") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names) // the time is in the name
	for i := 0; i+cpuProfileKeep < len(names); i++ {
		if err := os.Remove(filepath.Join(dir, names[i])); err != nil {
			return err
		}
	}
	return nil
}
