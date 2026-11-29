// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/moby/moby/client"
	"golang.org/x/sys/unix"
)

// Engine paths engineconf.Render writes; engine-stop cleans up under them.
const (
	engineExecRoot = "/run/sfe"
	engineDataRoot = "/var/lib/sfe"
	cgroupRoot     = "/sys/fs/cgroup"
)

// runEngineStop stops this server's engine and everything it started.
// sfed runs with live-restore and KillMode=process so that restarting it
// (an upgrade, a daemon.json change) keeps containers running; stopping
// the unit therefore leaves containerd shims and containers behind on
// purpose. Removing the package, wiping or re-initialising the server
// needs them gone, which is this command: stop every container through
// the engine, stop sfed, kill what is left in sfed's cgroup and the
// container scopes, and unmount the engine's and sfcd's workload mounts.
// sfcd should be stopped first so that it does not start containers again.
func runEngineStop(args []string, file, engineAPI string, out, diagnostic io.Writer) int {
	f := flag.NewFlagSet("engine-stop", flag.ContinueOnError)
	f.SetOutput(diagnostic)
	timeout := f.Duration("timeout", 30*time.Second, "how long each container gets to stop before it is killed")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return fail(diagnostic, err, 2)
	}
	if f.NArg() != 0 || file == "" {
		return fail(diagnostic, errors.New("usage: sfcd --config NODE.yaml engine-stop [--timeout 30s]"), 2)
	}
	c, err := config.LoadNode(file)
	if err != nil {
		return fail(diagnostic, err, 2)
	}
	if os.Geteuid() != 0 {
		return fail(diagnostic, errors.New("engine-stop must run as root"), 1)
	}
	if engineAPI == "" {
		engineAPI = config.DefaultEngineAPI
	}
	stopped, err := stopContainers(engineAPI, *timeout)
	if err != nil {
		fmt.Fprintf(diagnostic, "engine-stop: containers not stopped through the engine (%v); killing them\n", err)
	}
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		if b, err := exec.Command("systemctl", "stop", "sfed.service").CombinedOutput(); err != nil {
			fmt.Fprintf(diagnostic, "engine-stop: systemctl stop sfed: %v %s\n", err, strings.TrimSpace(string(b)))
		}
	}
	shims := killEngineShims("/proc", engineExecRoot+"/")
	ids := engineContainerIDs(filepath.Join(engineDataRoot, "containers"))
	killed := killEngineCgroups(cgroupRoot, ids, 10*time.Second, diagnostic)
	resetFailedScopes(ids)
	prefixes := []string{engineExecRoot, engineDataRoot, filepath.Join(c.Node.StateDir, "workload")}
	unmounted, left := unmountUnder("/proc/self/mountinfo", prefixes, unix.Unmount)
	fmt.Fprintf(out, "engine-stop: stopped %d containers, killed %d shims and %d cgroups, unmounted %d mounts\n", stopped, shims, killed, unmounted)
	if len(left) > 0 {
		fmt.Fprintf(diagnostic, "engine-stop: still mounted: %s\n", strings.Join(left, " "))
		return 1
	}
	return 0
}

// stopContainers stops every running container, in parallel.
func stopContainers(endpoint string, timeout time.Duration) (int, error) {
	api, err := client.New(client.WithHost(endpoint), client.WithAPIVersionNegotiation(), client.WithTimeout(timeout+15*time.Second))
	if err != nil {
		return 0, err
	}
	defer api.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout+30*time.Second)
	defer cancel()
	listed, err := api.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return 0, err
	}
	secs := int(timeout / time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	n := 0
	for _, it := range listed.Items {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := api.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &secs}); err == nil {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}(it.ID)
	}
	wg.Wait()
	return n, nil
}

// engineContainerIDs lists the containers the engine knows (its
// containers directory), so that engine-stop kills only their cgroups and
// never another engine's (Docker names its scopes the same way).
func engineContainerIDs(dir string) map[string]bool {
	ids := map[string]bool{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) == 64 {
			ids[e.Name()] = true
		}
	}
	return ids
}

// engineCgroup reports the cgroups engine-stop kills: sfed's unit (the
// shims stay there after the unit stops) and the cgroup of each of the
// engine's containers, docker-<id>.scope with the systemd driver or
// docker/<id> with cgroupfs.
func engineCgroup(parent, name string, ids map[string]bool) bool {
	if name == "sfed.service" {
		return true
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(name, "docker-"), ".scope"); ok && strings.HasPrefix(name, "docker-") {
		return ids[id]
	}
	return parent == "docker" && ids[name]
}

// killEngineCgroups writes cgroup.kill (cgroup v2) for every engine cgroup
// under root and waits up to wait for them to empty.
func killEngineCgroups(root string, ids map[string]bool, wait time.Duration, diagnostic io.Writer) int {
	var found []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if strings.Count(strings.TrimPrefix(p, root), "/") > 4 {
			return filepath.SkipDir
		}
		if engineCgroup(filepath.Base(filepath.Dir(p)), d.Name(), ids) {
			found = append(found, p)
			return filepath.SkipDir
		}
		return nil
	})
	n := 0
	for _, p := range found {
		if populated(p) {
			if err := os.WriteFile(filepath.Join(p, "cgroup.kill"), []byte("1"), 0); err != nil && !killProcs(p) {
				fmt.Fprintf(diagnostic, "engine-stop: kill %s: %v\n", p, err)
				continue
			}
			n++
		}
	}
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		busy := false
		for _, p := range found {
			busy = busy || populated(p)
		}
		if !busy {
			break
		}
	}
	return n
}

// killEngineShims sends SIGKILL to the engine's containerd shims: the
// containerd-shim processes whose -address is under the engine's exec
// root (Docker's shims point at /run/containerd and are left alone). On
// systemd they are also in sfed.service's cgroup; this covers a server
// without it. Killing a shim does not kill its container; the container
// cgroups go next.
func killEngineShims(proc, execRoot string) int {
	entries, _ := os.ReadDir(proc)
	n := 0
	var killed []int
	for _, e := range entries {
		var pid int
		if _, err := fmt.Sscan(e.Name(), &pid); err != nil || pid <= 1 {
			continue
		}
		b, err := os.ReadFile(filepath.Join(proc, e.Name(), "cmdline"))
		if err != nil || !engineShim(strings.Split(strings.TrimRight(string(b), "\x00"), "\x00"), execRoot) {
			continue
		}
		if unix.Kill(pid, unix.SIGKILL) == nil {
			n++
			killed = append(killed, pid)
		}
	}
	// SIGKILL is delivered asynchronously; wait for them to go so that
	// their mounts are free before unmounting.
	for end := time.Now().Add(5 * time.Second); len(killed) > 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		live := killed[:0]
		for _, pid := range killed {
			if unix.Kill(pid, 0) == nil {
				live = append(live, pid)
			}
		}
		killed = live
	}
	return n
}

func engineShim(argv []string, execRoot string) bool {
	if len(argv) == 0 || !strings.HasPrefix(filepath.Base(argv[0]), "containerd-shim") {
		return false
	}
	for i, a := range argv {
		if a == "-address" && i+1 < len(argv) {
			return strings.HasPrefix(argv[i+1], execRoot)
		}
		if v, ok := strings.CutPrefix(a, "-address="); ok {
			return strings.HasPrefix(v, execRoot)
		}
	}
	return false
}

// resetFailedScopes clears the failed state systemd keeps for the scopes
// of killed containers (docker-<id>.scope "loaded failed failed"), so they
// do not stay listed. Only the engine's own containers' scopes; a scope
// that is not loaded or not failed is left as it is.
func resetFailedScopes(ids map[string]bool) {
	if _, err := os.Stat("/run/systemd/system"); err != nil || len(ids) == 0 {
		return
	}
	// One unit per call: systemctl stops at a unit it does not know.
	for id := range ids {
		_ = exec.Command("systemctl", "reset-failed", "--quiet", "docker-"+id+".scope").Run()
	}
}

// populated reports whether cg (v2, or one v1 hierarchy) still has
// processes.
func populated(cg string) bool {
	if b, err := os.ReadFile(filepath.Join(cg, "cgroup.events")); err == nil {
		return strings.Contains(string(b), "populated 1")
	}
	b, err := os.ReadFile(filepath.Join(cg, "cgroup.procs"))
	return err == nil && strings.TrimSpace(string(b)) != ""
}

// killProcs sends SIGKILL to each process in cg, for cgroup v1 where
// there is no cgroup.kill.
func killProcs(cg string) bool {
	b, err := os.ReadFile(filepath.Join(cg, "cgroup.procs"))
	if err != nil {
		return false
	}
	for _, f := range strings.Fields(string(b)) {
		var pid int
		if _, err := fmt.Sscan(f, &pid); err == nil && pid > 1 {
			_ = unix.Kill(pid, unix.SIGKILL)
		}
	}
	return true
}

// unmountUnder unmounts every mount point strictly below one of prefixes,
// deepest first, lazily when a plain unmount fails. Mounts stacked on one
// point (propagation can add a copy) need another pass, so it reads
// mountinfo again until nothing is left or a pass removes nothing. It
// returns how many went and the ones still mounted.
func unmountUnder(mountinfo string, prefixes []string, unmount func(string, int) error) (int, []string) {
	total := 0
	var left []string
	for pass := 0; pass < 8; pass++ {
		var n int
		n, left = unmountPass(mountinfo, prefixes, unmount)
		total += n
		if n == 0 || len(left) == 0 && pass > 0 {
			break
		}
	}
	return total, left
}

func unmountPass(mountinfo string, prefixes []string, unmount func(string, int) error) (int, []string) {
	b, err := os.ReadFile(mountinfo)
	if err != nil {
		return 0, nil
	}
	var points []string
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		p := unescapeMount(fields[4])
		for _, pre := range prefixes {
			if strings.HasPrefix(p, strings.TrimSuffix(pre, "/")+"/") {
				points = append(points, p)
				break
			}
		}
	}
	sort.Slice(points, func(i, j int) bool { return strings.Count(points[i], "/") > strings.Count(points[j], "/") })
	n := 0
	var left []string
	seen := map[string]bool{}
	for _, p := range points {
		if seen[p] {
			continue
		}
		seen[p] = true
		if unmount(p, 0) == nil || unmount(p, unix.MNT_DETACH) == nil {
			n++
			continue
		}
		left = append(left, p)
	}
	return n, left
}

// unescapeMount undoes mountinfo's octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			var v int
			if _, err := fmt.Sscanf(s[i+1:i+4], "%03o", &v); err == nil {
				out.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}
