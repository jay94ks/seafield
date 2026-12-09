// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// validateSlow is how long one whole-state validation may take before its
// slowest stages are logged. Every Raft entry pays one (on vps1 about 245ms
// in the lab), so the log names where that time goes on a real state.
const validateSlow = 100 * time.Millisecond

// validateLogEvery paces the slow-validation log.
const validateLogEvery = time.Minute

var validateLog struct {
	mu   sync.Mutex
	last time.Time
	// count and worst cover the slow validations since the last line.
	count int
	worst time.Duration
}

// validateLaps times the stages of one validateStage call. Reading the clock
// once per stage costs well under a microsecond for the whole run.
type validateLaps struct {
	start, at time.Time
	stages    []validateLap
}

type validateLap struct {
	name string
	took time.Duration
}

func newValidateLaps() *validateLaps {
	now := time.Now()
	return &validateLaps{start: now, at: now, stages: make([]validateLap, 0, 32)}
}

func (l *validateLaps) lap(name string) {
	now := time.Now()
	l.stages = append(l.stages, validateLap{name, now.Sub(l.at)})
	l.at = now
}

// done logs the five slowest stages when the whole run was slow, at most once
// a minute, with how many slow runs the line stands for.
func (l *validateLaps) done() {
	total := time.Since(l.start)
	if total < validateSlow {
		return
	}
	validateLog.mu.Lock()
	validateLog.count++
	validateLog.worst = max(validateLog.worst, total)
	if time.Since(validateLog.last) < validateLogEvery {
		validateLog.mu.Unlock()
		return
	}
	count, worst := validateLog.count, validateLog.worst
	validateLog.last, validateLog.count, validateLog.worst = time.Now(), 0, 0
	validateLog.mu.Unlock()
	logsub.Infof(logsub.Raft, "%s", l.line(total, count, worst))
}

func (l *validateLaps) line(total time.Duration, count int, worst time.Duration) string {
	stages := slices.Clone(l.stages)
	slices.SortStableFunc(stages, func(a, b validateLap) int { return int(b.took - a.took) })
	parts := make([]string, 0, 5)
	for _, s := range stages[:min(5, len(stages))] {
		parts = append(parts, fmt.Sprintf("%s=%s", s.name, s.took.Round(time.Millisecond)))
	}
	return fmt.Sprintf("state validation slow: %s (%d slow in the last period, worst %s); slowest stages: %s", total.Round(time.Millisecond), count, worst.Round(time.Millisecond), strings.Join(parts, " "))
}
