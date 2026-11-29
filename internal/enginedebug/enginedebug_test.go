// SPDX-License-Identifier: Apache-2.0

package enginedebug

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engineops"
)

func TestValidate(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	q := func(level, until string) SetLogLevel {
		return SetLogLevel{Request: engineops.Request{Op: "log-level"}, Level: level, Until: until}
	}
	for _, c := range []struct {
		name string
		q    SetLogLevel
		ok   bool
		end  time.Time
	}{
		{"debug until next change", q("debug", ""), true, time.Time{}},
		{"reset", q("", ""), true, time.Time{}},
		{"error level", q("error", ""), true, time.Time{}},
		{"debug for an hour", q("debug", at(time.Hour)), true, now.Add(time.Hour)},
		{"exactly max", q("debug", at(MaxFor)), true, now.Add(MaxFor)},
		{"over max", q("debug", at(MaxFor+time.Second)), false, time.Time{}},
		{"in the past", q("debug", at(-time.Second)), false, time.Time{}},
		{"now", q("debug", at(0)), false, time.Time{}},
		{"reset with until", q("", at(time.Hour)), false, time.Time{}},
		{"trace", q("trace", ""), false, time.Time{}},
		{"bad time", q("debug", "tomorrow"), false, time.Time{}},
		{"wrong op", SetLogLevel{Request: engineops.Request{Op: "logs"}, Level: "debug"}, false, time.Time{}},
	} {
		end, err := c.q.Validate(now)
		if (err == nil) != c.ok || !end.Equal(c.end) {
			t.Errorf("%s: %v %v", c.name, end, err)
		}
	}
}

func TestValidLevel(t *testing.T) {
	for _, l := range Levels {
		if !ValidLevel(l) {
			t.Errorf("%s", l)
		}
	}
	for _, l := range []string{"", "Debug", "fatal", "warning"} {
		if ValidLevel(l) {
			t.Errorf("%q accepted", l)
		}
	}
}
