// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"fmt"
	"sync"
	"time"
)

// A wait point logs once when it is entered, with the reason, and once when it
// is left, with how long it lasted; retries in between log nothing. A change of
// reason while waiting logs the new reason once.
type waitState struct {
	reason string
	since  time.Time
}

var waits = struct {
	mu sync.Mutex
	m  map[string]*waitState
}{m: map[string]*waitState{}}

// maxWaitKeys bounds the table: keys carry app and task names, so a node that
// runs for months must not keep one per name it ever saw. The oldest entry is
// evicted when the table is full; an evicted key just logs again next time.
const maxWaitKeys = 4096

// storeLocked sets k, evicting the oldest entry (by since) when k is new and
// the table is full. waits.mu is held.
func storeLocked(k string, st *waitState) {
	if _, have := waits.m[k]; !have && len(waits.m) >= maxWaitKeys {
		oldest, first := "", true
		var at time.Time
		for key, v := range waits.m {
			if first || v.since.Before(at) {
				oldest, at, first = key, v.since, false
			}
		}
		delete(waits.m, oldest)
	}
	waits.m[k] = st
}

// WaitEnter marks key as waiting for reason. It logs at info when the wait
// starts and when its reason changes, never on a repeat of the same reason.
func WaitEnter(sub Sub, key, format string, args ...any) {
	reason := fmt.Sprintf(format, args...)
	waits.mu.Lock()
	cur := waits.m[string(sub)+"\x00"+key]
	switch {
	case cur == nil:
		storeLocked(string(sub)+"\x00"+key, &waitState{reason: reason, since: time.Now()})
		waits.mu.Unlock()
		Infof(sub, "waiting: %s: %s", key, reason)
	case cur.reason != reason:
		cur.reason = reason
		waits.mu.Unlock()
		Infof(sub, "still waiting: %s: now %s", key, reason)
	default:
		waits.mu.Unlock()
	}
}

// WaitExit ends the wait of key. It logs once, with the time waited, and only
// when WaitEnter had started one.
func WaitExit(sub Sub, key, format string, args ...any) {
	waits.mu.Lock()
	k := string(sub) + "\x00" + key
	cur := waits.m[k]
	delete(waits.m, k)
	waits.mu.Unlock()
	if cur == nil {
		return
	}
	Infof(sub, "wait over: %s after %s: %s", key, time.Since(cur.since).Round(time.Millisecond), fmt.Sprintf(format, args...))
}

// Changed logs text at info the first time it is seen for key and again only
// when it differs from the last one logged for key: a refusal that repeats
// every pass with the same reason is one line. ClearChanged forgets key.
func Changed(sub Sub, key, format string, args ...any) {
	ChangedDetail(sub, key, fmt.Sprintf(format, args...), "")
}

// ChangedDetail is Changed for a line with a part that differs every time (an
// age, an index): only text decides whether it is logged, detail follows it.
func ChangedDetail(sub Sub, key, text, detail string) {
	waits.mu.Lock()
	k := "changed\x00" + string(sub) + "\x00" + key
	cur := waits.m[k]
	if cur != nil && cur.reason == text {
		waits.mu.Unlock()
		return
	}
	storeLocked(k, &waitState{reason: text, since: time.Now()})
	waits.mu.Unlock()
	Warnf(sub, "%s: %s%s", key, text, detail)
}

// ClearChanged forgets the last text of key, so the next one logs again.
func ClearChanged(sub Sub, key string) {
	waits.mu.Lock()
	delete(waits.m, "changed\x00"+string(sub)+"\x00"+key)
	waits.mu.Unlock()
}
