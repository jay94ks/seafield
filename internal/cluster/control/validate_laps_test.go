// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"
	"time"
)

// The slow-validation line names the slowest stages first.
func TestValidateLapsLineNamesSlowestStages(t *testing.T) {
	l := &validateLaps{stages: []validateLap{{"members", 2 * time.Millisecond}, {"resource-projection", 90 * time.Millisecond}, {"catalog", 30 * time.Millisecond}}}
	line := l.line(150*time.Millisecond, 3, 200*time.Millisecond)
	if !strings.Contains(line, "slowest stages: resource-projection=90ms catalog=30ms members=2ms") || !strings.Contains(line, "3 slow") {
		t.Fatal(line)
	}
}
