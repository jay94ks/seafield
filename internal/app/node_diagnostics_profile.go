// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"errors"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ErrProfileBusy: another diagnostics read is recording a CPU profile; the
// Go runtime runs one CPU profile per process at a time.
var ErrProfileBusy = errors.New("a CPU profile is already being recorded on this server")

var diagnosticCPUProfile sync.Mutex

// diagnosticProfiles returns the heap and goroutine profiles and, when
// seconds > 0, a CPU profile of that length, in the order CPU, heap,
// goroutine: when the bundle cannot hold them all, the goroutine profile is
// left out first, then the heap profile. The heap profile is the runtime's
// in-use and allocation samples as of the last GC. A cancelled read stops the
// CPU profile early and fails.
func diagnosticProfiles(ctx context.Context, seconds uint8) ([]diagnosticProfile, error) {
	if seconds > control.NodeDiagnosticsMaxCPUProfileSeconds {
		return nil, errors.New("CPU profile too long")
	}
	out := []diagnosticProfile{}
	if seconds > 0 {
		if !diagnosticCPUProfile.TryLock() {
			return nil, ErrProfileBusy
		}
		var cpu bytes.Buffer
		err := pprof.StartCPUProfile(&cpu)
		if err != nil {
			diagnosticCPUProfile.Unlock()
			return nil, ErrProfileBusy
		}
		timer := time.NewTimer(time.Duration(seconds) * time.Second)
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-timer.C:
		}
		timer.Stop()
		pprof.StopCPUProfile()
		diagnosticCPUProfile.Unlock()
		if err != nil {
			return nil, err
		}
		out = append(out, diagnosticProfile{"profile-cpu.pb.gz", cpu.Bytes()})
	}
	var heap bytes.Buffer
	if p := pprof.Lookup("heap"); p != nil && p.WriteTo(&heap, 0) == nil {
		out = append(out, diagnosticProfile{"profile-heap.pb.gz", heap.Bytes()})
	}
	var goroutines bytes.Buffer
	if p := pprof.Lookup("goroutine"); p != nil && p.WriteTo(&goroutines, 0) == nil {
		out = append(out, diagnosticProfile{"profile-goroutine.pb.gz", goroutines.Bytes()})
	}
	return out, nil
}

// GoroutineGroup is goroutines standing at one stack: how many, and the
// function at the top of it.
type GoroutineGroup struct {
	Count int
	Frame string
}

// goroutineTopGroups bounds how many groups the status carries.
const goroutineTopGroups = 20

// goroutineTop summarizes the debug=1 goroutine profile: the n largest
// groups by their top frame.
func goroutineTop(n int) []GoroutineGroup {
	p := pprof.Lookup("goroutine")
	if p == nil {
		return nil
	}
	var text bytes.Buffer
	if p.WriteTo(&text, 1) != nil {
		return nil
	}
	return parseGoroutineTop(text.String(), n)
}

// parseGoroutineTop reads debug=1 text: a group starts with "N @ 0x...", its
// frames follow as "#\t0xPC\tfunc+0xOFF\tfile:line".
func parseGoroutineTop(text string, n int) []GoroutineGroup {
	var groups []GoroutineGroup
	count := 0
	for _, line := range strings.Split(text, "\n") {
		if at := strings.Index(line, " @ "); at > 0 {
			count, _ = strconv.Atoi(line[:at])
			continue
		}
		if count > 0 && strings.HasPrefix(line, "#") {
			fields := strings.Split(line, "\t")
			frame := ""
			if len(fields) >= 3 {
				frame = fields[2]
				if i := strings.LastIndex(frame, "+0x"); i > 0 {
					frame = frame[:i]
				}
			}
			groups = append(groups, GoroutineGroup{count, frame})
			count = 0
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Count > groups[j].Count })
	if len(groups) > n {
		groups = groups[:n]
	}
	return groups
}
