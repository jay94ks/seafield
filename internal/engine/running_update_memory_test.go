// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRunningUpdateMemoryHigh(t *testing.T) {
	one, zero := int64(1<<20), int64(0)
	if err := (RunningUpdate{MemoryHigh: &one}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (RunningUpdate{MemorySwapHigh: &one}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []RunningUpdate{{MemoryHigh: &zero}, {MemorySwapHigh: &zero}, {}} {
		if bad.Validate() == nil {
			t.Fatal("accepted", bad)
		}
	}
	// A request without the memory fields is the one older engines read: the
	// engine refuses unknown fields.
	raw, _ := json.Marshal(UpdateRunningQ{Container: "c", LogOpts: map[string]string{"max-file": "2"}})
	if strings.Contains(string(raw), "Memory") {
		t.Fatal(string(raw))
	}
	raw, _ = json.Marshal(UpdateRunningQ{Container: "c", MemoryHigh: &one})
	if !strings.Contains(string(raw), `"MemoryHigh":1048576`) {
		t.Fatal(string(raw))
	}
}
