// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/wait"
)

// stepReads collects, for every module step, the object keys (and prefixes,
// ending in "*") its goroutine read while it ran, over every test of the
// package.
var stepReads = struct {
	sync.Mutex
	running map[uint64]string // goroutine -> step
	keys    map[string]map[string]struct{}
	active  atomic.Int32
}{running: map[uint64]string{}, keys: map[string]map[string]struct{}{}}

func goroutineID() uint64 {
	var buf [64]byte
	b := buf[:runtime.Stack(buf[:], false)]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	if i := bytes.IndexByte(b, ' '); i > 0 {
		b = b[:i]
	}
	id, _ := strconv.ParseUint(string(b), 10, 64)
	return id
}

func TestMain(m *testing.M) {
	traceStep := func(step string, run func()) {
		id := goroutineID()
		stepReads.Lock()
		stepReads.running[id] = step
		stepReads.Unlock()
		stepReads.active.Add(1)
		defer func() {
			stepReads.active.Add(-1)
			stepReads.Lock()
			delete(stepReads.running, id)
			stepReads.Unlock()
		}()
		run()
	}
	testModuleStep.Store(&traceStep)
	stop := state.TraceObjectReadsForTest(func(key string, prefix bool) {
		if stepReads.active.Load() == 0 {
			return
		}
		id := goroutineID()
		stepReads.Lock()
		defer stepReads.Unlock()
		step, ok := stepReads.running[id]
		if !ok {
			return
		}
		if prefix {
			key += "*"
		}
		set := stepReads.keys[step]
		if set == nil {
			set = map[string]struct{}{}
			stepReads.keys[step] = set
		}
		set[key] = struct{}{}
	})
	checkShared := state.GuardSharedObjectsForTest()
	code := m.Run()
	stop()
	if err := checkShared(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	if code == 0 && !checkStepBooks() {
		code = 1
	}
	if path := os.Getenv("SFC_STEP_READS"); path != "" {
		var out bytes.Buffer
		steps := make([]string, 0, len(stepReads.keys))
		for s := range stepReads.keys {
			steps = append(steps, s)
		}
		sort.Strings(steps)
		for _, s := range steps {
			keys := make([]string, 0, len(stepReads.keys[s]))
			for k := range stepReads.keys[s] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			fmt.Fprintf(&out, "%s\n", s)
			for _, k := range keys {
				fmt.Fprintf(&out, "\t%q\n", k)
			}
		}
		_ = os.WriteFile(path, out.Bytes(), 0o644)
	}
	os.Exit(code)
}

// checkStepBooks fails the package when a module step that declares books
// read a committed key outside them in any test: the step would miss a wake
// (module-event-loop.md E3).
func checkStepBooks() bool {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	ok := true
	for _, step := range r.moduleStepLoop().Steps {
		var books []string
		for _, on := range step.On {
			if on.Kind != wait.Books {
				continue
			}
			for _, k := range on.Keys {
				if !strings.HasSuffix(k, "/") {
					books = append(books, k)
				}
			}
		}
		if books == nil {
			continue
		}
		stepReads.Lock()
		for read := range stepReads.keys[step.Name] {
			if !bookCovers(books, read) {
				fmt.Fprintf(os.Stderr, "module step %s read %q outside its books %v\n", step.Name, read, books)
				ok = false
			}
		}
		stepReads.Unlock()
	}
	return ok
}
