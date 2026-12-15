// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestWaitLogsEntryAndExitOnce(t *testing.T) {
	var out bytes.Buffer
	g := New(&out, 1<<16)
	old := Default()
	SetDefault(g)
	defer SetDefault(old)
	for i := 0; i < 5; i++ {
		WaitEnter(Engine, "k", "reason a")
	}
	WaitEnter(Engine, "k", "reason b")
	WaitExit(Engine, "k", "done")
	WaitExit(Engine, "k", "done")
	for i := 0; i < 3; i++ {
		Changed(Engine, "c", "same")
	}
	Changed(Engine, "c", "other")
	text := out.String()
	for what, want := range map[string]int{"waiting: k: reason a": 1, "now reason b": 1, "wait over: k": 1, "c: same": 1, "c: other": 1} {
		if got := strings.Count(text, what); got != want {
			t.Fatalf("%q logged %d times, want %d:\n%s", what, got, want, text)
		}
	}
}

func TestWaitTableIsBounded(t *testing.T) {
	var out bytes.Buffer
	old := Default()
	SetDefault(New(&out, 1<<16))
	defer SetDefault(old)
	for i := 0; i < 3*maxWaitKeys; i++ {
		Changed(Engine, fmt.Sprintf("bound-%d", i), "x")
		WaitEnter(Engine, fmt.Sprintf("bound-wait-%d", i), "y")
	}
	waits.mu.Lock()
	n := len(waits.m)
	waits.mu.Unlock()
	if n > maxWaitKeys {
		t.Fatalf("table holds %d entries, cap %d", n, maxWaitKeys)
	}
	// An evicted key logs again.
	before := strings.Count(out.String(), "bound-0: x")
	Changed(Engine, "bound-0", "x")
	if strings.Count(out.String(), "bound-0: x") != before+1 {
		t.Fatal("evicted key did not log again")
	}
}
