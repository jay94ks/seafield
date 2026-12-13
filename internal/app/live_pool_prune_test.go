// SPDX-License-Identifier: Apache-2.0

package app

import "testing"

func TestLiveBackendsPruneForgetsGoneKeys(t *testing.T) {
	var l liveBackends
	for _, k := range []string{"a", "b", "c"} {
		l.revision(k, nil, 0, nil, false)
	}
	l.prune(map[string]bool{"b": true})
	if len(l.rev) != 1 {
		t.Fatalf("rev=%d, want 1", len(l.rev))
	}
	if _, ok := l.rev["b"]; !ok {
		t.Fatal("b dropped")
	}
}
