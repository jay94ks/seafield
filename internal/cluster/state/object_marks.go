// SPDX-License-Identifier: Apache-2.0

package state

import (
	"sync/atomic"
)

// ObjectsMark identifies the committed objects under one key prefix. Two
// States with the same mark have the same objects under that prefix; a
// different mark usually means a change there, and may also come from a
// change elsewhere on a shared path (a reader decodes again, a wake is sent
// twice, never missed). A memo or a Books wake on a prefix compares marks
// instead of decoding the subtree (devel/design/module-event-loop.md E3).
type ObjectsMark struct{ ch <-chan struct{} }

// ObjectsMark reads the mark of prefix. The tree path-copies every node on
// the way to a changed key, and each copied node gets a new watch channel,
// so the channel of the node that covers prefix is the subtree's identity.
func (s State) ObjectsMark(prefix string) ObjectsMark {
	s.readKey(prefix, true)
	if s.objects.root == nil {
		return ObjectsMark{}
	}
	return ObjectsMark{s.objects.root.Root().Iterator().SeekPrefixWatch([]byte(prefix))}
}

// testObjectReads is for tests only: when set, Object, Objects and
// RangeObjects report the key or prefix they read, so a test can check that
// a loop step reads only the books it declares (module-event-loop.md E3).
// Production never sets it; the cost is one atomic load per read. Tests that
// set it do not run in parallel.
var testObjectReads atomic.Pointer[func(key string, prefix bool)]

// TraceObjectReadsForTest sets f as the test-only read tracer until the
// returned stop runs. f must be safe for concurrent use.
func TraceObjectReadsForTest(f func(key string, prefix bool)) (stop func()) {
	testObjectReads.Store(&f)
	return func() { testObjectReads.Store(nil) }
}

// PauseObjectReadTraceForTest turns the test read tracer off until resume runs,
// for a test of a memo keyed by ObjectsID (a traced state never hits it).
func PauseObjectReadTraceForTest() (resume func()) {
	old := testObjectReads.Swap(nil)
	return func() { testObjectReads.Store(old) }
}

func traceObjectRead(key string, prefix bool) {
	if f := testObjectReads.Load(); f != nil {
		(*f)(key, prefix)
	}
}
