// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The operator who runs `show` on a new cluster is told how many voters have a
// valid signed seal key, the majority needed, which voters are missing and that
// they publish by themselves shortly.
func TestNoRecipientsTextNamesWhatIsMissing(t *testing.T) {
	got := noRecipientsText(3, 2, []control.MissingVoter{{Key: [32]byte{2}, Name: "node-b"}, {Key: [32]byte{3}, Name: "node-c"}})
	for _, want := range []string{"only 1 of 3 voters", "majority of 2", "node-b (", "node-c (", "publishes its key by itself"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q is missing from %q", want, got)
		}
	}
}
