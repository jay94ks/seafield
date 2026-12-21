// SPDX-License-Identifier: Apache-2.0

package control

import (
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// appPending is the index of the commands an app still waits to be settled:
// a stage whose command was dispatched and has no result, and a retirement
// mutation in the same state. The admission of a command asks "which app waits
// for this one" and used to find out by reading every app of the book.
//
// It is derived from the entries and holds nothing the entries do not: it is
// never stored, never a Raft write, and a book decoded from a snapshot builds
// it again from its entries the first time it is asked. setEntry and setEntries
// keep it in step inside the same reduce that changes the entry, so it is as
// current as the book it belongs to.
type appPending struct {
	once    sync.Once
	done    atomic.Bool
	stages  map[string]map[string]struct{} // stage key -> app keys
	removes map[string]map[string]struct{} // command key -> app keys
}

// appPendingVerify makes every use of the index be compared with the full read
// it replaces and refuse (panic) on a difference. The package's tests turn it
// on (apps_pending_index_test.go), so the whole suite is the equivalence test.
var appPendingVerify bool

func pendingPhase(p reconcile.Phase) bool {
	return p == reconcile.Dispatched || p == reconcile.RecoveryRequired
}

// pendingKeys are the stage keys and the removal command keys that the entry
// waits to settle.
func pendingKeys(entry appEntry) (stages, removes []string) {
	if e, ok := entry.Inventory.Execution(); ok {
		for _, step := range e.Steps() {
			stage, _ := e.StageCommand(step.Key)
			if stage.Command != nil && stage.Result == nil && stage.HasPending && pendingPhase(stage.Pending) {
				stages = append(stages, step.Key)
			}
		}
	}
	if r, ok := entry.Inventory.Retirement(); ok {
		for _, t := range r.Targets {
			for _, m := range []*deployment.Mutation{t.Drain, t.Proof, t.Delete} {
				if m != nil && m.Result == nil && m.Journal.Pending != nil && pendingPhase(m.Journal.Pending.Phase) {
					removes = append(removes, m.Command.Key)
				}
			}
		}
	}
	return stages, removes
}

func (x *appPending) add(app string, stages, removes []string) {
	for _, k := range stages {
		if x.stages[k] == nil {
			x.stages[k] = map[string]struct{}{}
		}
		x.stages[k][app] = struct{}{}
	}
	for _, k := range removes {
		if x.removes[k] == nil {
			x.removes[k] = map[string]struct{}{}
		}
		x.removes[k][app] = struct{}{}
	}
}

func (x *appPending) drop(app string, stages, removes []string) {
	for _, k := range stages {
		delete(x.stages[k], app)
		if len(x.stages[k]) == 0 {
			delete(x.stages, k)
		}
	}
	for _, k := range removes {
		delete(x.removes[k], app)
		if len(x.removes[k]) == 0 {
			delete(x.removes, k)
		}
	}
}

// pendingIndex builds the index from the entries once.
func (a Apps) pendingIndex() *appPending {
	x := a.pending
	if x == nil {
		// A book assembled without one: build an index for this question alone.
		x = &appPending{}
	}
	x.once.Do(func() {
		defer x.done.Store(true)
		x.stages, x.removes = map[string]map[string]struct{}{}, map[string]map[string]struct{}{}
		for key, entry := range a.appEntries {
			s, r := pendingKeys(entry)
			x.add(key, s, r)
		}
	})
	return x
}

// built says whether the index was built from the entries yet.
func (x *appPending) built() bool { return x.done.Load() }

// copy is an owned index with the same content (an index not built yet stays
// unbuilt and is made from the copy's entries when asked).
func (x *appPending) copy() *appPending {
	n := &appPending{}
	if x == nil || !x.built() {
		return n
	}
	n.once.Do(func() {
		defer n.done.Store(true)
		n.stages, n.removes = map[string]map[string]struct{}{}, map[string]map[string]struct{}{}
		for k, apps := range x.stages {
			n.stages[k] = maps.Clone(apps)
		}
		for k, apps := range x.removes {
			n.removes[k] = maps.Clone(apps)
		}
	})
	return n
}

// pendingStageApps are the apps (sorted) with a dispatched, unsettled stage
// under the stage key.
func (a Apps) pendingStageApps(stage string) []string {
	x := a.pendingIndex()
	out := slices.Sorted(maps.Keys(x.stages[stage]))
	if appPendingVerify {
		var scan []string
		for key, entry := range a.appEntries {
			if s, _ := pendingKeys(entry); slices.Contains(s, stage) {
				scan = append(scan, key)
			}
		}
		slices.Sort(scan)
		if !slices.Equal(scan, out) {
			panic("control: the pending-stage index differs from the book for " + stage)
		}
	}
	return out
}

// pendingRemovalApps are the apps (sorted) with a dispatched, unsettled
// retirement mutation whose command is under the key.
func (a Apps) pendingRemovalApps(commandKey string) []string {
	x := a.pendingIndex()
	out := slices.Sorted(maps.Keys(x.removes[commandKey]))
	if appPendingVerify {
		var scan []string
		for key, entry := range a.appEntries {
			if _, r := pendingKeys(entry); slices.Contains(r, commandKey) {
				scan = append(scan, key)
			}
		}
		slices.Sort(scan)
		if !slices.Equal(scan, out) {
			panic("control: the pending-removal index differs from the book for " + commandKey)
		}
	}
	return out
}
