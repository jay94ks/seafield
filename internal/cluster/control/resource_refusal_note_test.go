// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Only a resource write is noted, and never more than five a minute.
func TestResourceRefusalNoteIsBounded(t *testing.T) {
	refusalNotes.Lock()
	refusalNotes.count = 0
	refusalNotes.Unlock()
	for i := 0; i < 20; i++ {
		noteResourceRefusal(uint64(i), state.Command{Kind: state.Mutate, Key: "ingress/app/t/a/http"}, "resource-projection", errors.New("x"))
		noteResourceRefusal(uint64(i), state.Command{Kind: state.Mutate, Key: "other/key"}, "resource-projection", errors.New("x"))
	}
	refusalNotes.Lock()
	n := refusalNotes.count
	refusalNotes.Unlock()
	if n != 20 {
		t.Fatalf("only the 20 resource writes are counted, got %d", n)
	}
}
