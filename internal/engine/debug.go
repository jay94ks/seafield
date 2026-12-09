// SPDX-License-Identifier: Apache-2.0

package engine

// This file (formerly package enginedebug) holds the bodies of purpose 40 EngineDebug (sfed
// serves, seafield/docs/sfcd-socket.md): change the engine's log level for
// a while without a restart, and read the engine's own recent log lines
// from its in-memory ring.

import (
	"fmt"
	"time"
)

// Levels, lowest first.
var DebugLevels = []string{"debug", "info", "warn", "error"}

// MaxFor is the longest a raised level may last before the engine goes
// back to the level in daemon.json.
const DebugMaxFor = 24 * time.Hour

// SetLogLevel is op "log-level". sfcd sends it on start and on reload from
// node.yaml diagnostics.debug (name "engine"); debug is never turned on
// remotely. Until "" holds Level until the next change; an Until (RFC 3339,
// within MaxFor) returns to the configured level then. Level "" (Until "")
// returns to the configured level now.
type DebugSetLogLevel struct {
	Request
	Level string
	Until string
}

// LogLevelSet is its answer: the level now, the configured one, and when
// the engine goes back ("" when it already is there).
type DebugLogLevelSet struct {
	Reply
	Level      string
	Configured string
	Until      string
}

// Validate checks q against now and returns its end time (zero when the
// level holds until the next change, or for a reset).
func (q DebugSetLogLevel) Validate(now time.Time) (time.Time, error) {
	if q.Op != "log-level" {
		return time.Time{}, fmt.Errorf("not log-level")
	}
	if q.Level == "" {
		if q.Until != "" {
			return time.Time{}, fmt.Errorf("a reset takes no until")
		}
		return time.Time{}, nil
	}
	if !DebugValidLevel(q.Level) {
		return time.Time{}, fmt.Errorf("level %q is not one of %v", q.Level, DebugLevels)
	}
	if q.Until == "" {
		return time.Time{}, nil
	}
	until, err := time.Parse(time.RFC3339, q.Until)
	if err != nil {
		return time.Time{}, fmt.Errorf("until: %w", err)
	}
	if !until.After(now) || until.Sub(now) > DebugMaxFor {
		return time.Time{}, fmt.Errorf("until must be within %s from now", DebugMaxFor)
	}
	return until.UTC(), nil
}

// ValidLevel reports whether l is a level the engine knows.
func DebugValidLevel(l string) bool {
	for _, v := range DebugLevels {
		if v == l {
			return true
		}
	}
	return false
}

// MaxBytes caps one "logs" answer's Lines, counted as each line's JSON (the
// answer limit is 128KiB).
const DebugMaxBytes = 64 << 10

// ReadLogs is op "logs": the engine's own lines after seq After, up to
// MaxBytes of lines (0 means MaxBytes), at least one line when any.
type DebugReadLogs struct {
	Request
	After    uint64
	MaxBytes int
}

// Logs is its answer. Seqs restart with each engine Boot. Gap names lines
// after After that the ring already dropped.
type DebugLogs struct {
	Reply
	Boot        string
	First, Last uint64
	Gap         *EventsRange
	Lines       []DebugLine
}

// Line is one engine log line.
type DebugLine struct {
	Seq   uint64
	Time  string
	Level string
	Msg   string
}
