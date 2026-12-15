// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestCommittedTextNamesTheRefusal(t *testing.T) {
	got := committedText(&cluster.Committed{Result: state.Result{Code: state.ConditionFailed, Reason: "app revision moved"}, RaftIndex: 41, Term: 3})
	for _, want := range []string{"condition-failed", "raft index 41", "term 3", "app revision moved"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "&{") || committedText(nil) == "" {
		t.Fatalf("raw struct or empty text: %q", got)
	}
}
