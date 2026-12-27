// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A child node's log is kept across Restart, so a test can assert on what
// a node logged before and after it came back.
func TestChildLogSurvivesRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(2))
	before := len(c.Log(1).Text())
	if err := c.Restart(1); err != nil {
		t.Fatal(err)
	}
	after := c.Log(1).Text()
	if len(after) <= before || !strings.Contains(after, "level=") {
		t.Fatalf("restart added no log lines (before %d bytes, after %d)", before, len(after))
	}
}
