//go:build linux

// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestDiskLooksOneOutstanding(t *testing.T) {
	var looks diskLooks
	var started atomic.Int32
	release := make(chan struct{})
	look := func() (bool, bool) { started.Add(1); <-release; return false, true }
	expired := make(chan struct{})
	close(expired)
	for range 3 {
		if removed, back := looks.get("k", expired, look); removed || back {
			t.Fatal("an answer before the look ended")
		}
	}
	for range 500 {
		if started.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A look that never ends counts as removed.
	looks.mu.Lock()
	looks.rows["k"].since = time.Now().Add(-2 * diskLookStuck)
	looks.mu.Unlock()
	if removed, _ := looks.get("k", expired, look); !removed || started.Load() != 1 {
		t.Fatalf("stuck look: removed=%v started=%d", removed, started.Load())
	}
	close(release)
	wait := make(chan struct{})
	time.AfterFunc(5*time.Second, func() { close(wait) })
	if removed, back := looks.get("k", wait, look); removed || !back {
		t.Fatalf("after the look: removed=%v back=%v", removed, back)
	}
}
