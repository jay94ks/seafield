// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"fmt"
	"sync"
	"time"
)

// limiter lets one line per key through each interval and counts the rest.
type limiter struct {
	mu   sync.Mutex
	keys map[string]*limitState
}

type limitState struct {
	next       time.Time
	suppressed int
}

var warnLimit = &limiter{keys: map[string]*limitState{}}

// allow reports whether a line for key may be written at now, and how many
// lines since the last written one were dropped.
func (l *limiter) allow(key string, now time.Time, every time.Duration) (ok bool, dropped int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.keys[key]
	if s == nil {
		s = &limitState{}
		l.keys[key] = s
	}
	if now.Before(s.next) {
		s.suppressed++
		return false, 0
	}
	dropped = s.suppressed
	s.suppressed = 0
	s.next = now.Add(every)
	return true, dropped
}

// WarnEvery is Warnf for a line a hot path can repeat many times a second:
// at most one line per key every interval, carrying the number of lines
// dropped since the last one. The ring stays for other messages.
func WarnEvery(sub Sub, key string, every time.Duration, format string, args ...any) {
	ok, dropped := warnLimit.allow(string(sub)+"\x00"+key, time.Now(), every)
	if !ok {
		return
	}
	msg := fmt.Sprintf(format, args...)
	if dropped > 0 {
		msg += fmt.Sprintf(" (%d similar lines suppressed)", dropped)
	}
	For(sub).Warn(msg)
}
