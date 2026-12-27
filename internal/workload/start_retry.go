// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"sync"
	"time"
)

const (
	startRetryFirst = 5 * time.Second
	startRetryMax   = 5 * time.Minute
)

// startTry is the last time this process sent the Start of a container and how
// many times it sent it again. It is memory only: the stored format is
// unchanged, and a restart counts from the start of the process.
type startTry struct {
	at      time.Time
	repeats int
}

var startTries sync.Map // native container ID -> startTry

// startTried records a Start sent now. again says it repeats an earlier one.
func startTried(native string, again bool) {
	t := startTry{at: retireNow()}
	if v, ok := startTries.Load(native); ok && again {
		t.repeats = v.(startTry).repeats + 1
	}
	startTries.Store(native, t)
}

// startRetryDue says whether the same Start may go again: the interval is
// 5 seconds, doubling with each repeat up to 5 minutes, counted from the last
// Start this process sent (or from the start of this process).
func startRetryDue(native string) bool {
	last, repeats := retireFirstPass, 0
	if v, ok := startTries.Load(native); ok {
		t := v.(startTry)
		last, repeats = t.at, t.repeats
	}
	wait := startRetryFirst
	for i := 0; i < repeats && wait < startRetryMax; i++ {
		wait *= 2
	}
	if wait > startRetryMax {
		wait = startRetryMax
	}
	return !retireNow().Before(last.Add(wait))
}

// forgetNative drops what this process kept about the Start and the stop of a
// container that is gone or has ended.
func forgetNative(native string) {
	if native == "" {
		return
	}
	startTries.Delete(native)
	stopSentAt.Delete(native)
}
