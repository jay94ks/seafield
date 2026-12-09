// SPDX-License-Identifier: Apache-2.0

package wait

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// LimitError is Until's answer when the limit passed first. It says what was
// awaited, so the caller can answer with a Refusal (W14) instead of a bare
// timeout.
type LimitError struct {
	Name  string
	On    []Source
	Limit time.Duration
}

func (e *LimitError) Error() string {
	on := make([]string, 0, len(e.On))
	for _, s := range e.On {
		on = append(on, string(s.Kind)+keysText(s.Keys))
	}
	return fmt.Sprintf("%s: still waiting after %s (on %s)", e.Name, e.Limit, strings.Join(on, " "))
}

// Until checks cond, then again each time one of on wakes, until cond is
// true, it fails, limit passes or ctx ends. It never polls: with no wake
// it checks once more only at the limit (W2), so a missed wake costs at most
// the limit, never a wrong answer.
func Until(ctx context.Context, h *Hub, name string, limit time.Duration, on []Source, cond func() (bool, error)) error {
	sub := h.Watch(name, on...)
	defer sub.Close()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		// Subscribed before the first check, so a change between the
		// check and the wait still wakes.
		done, err := cond()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-sub.C:
			sub.Reasons()
		case <-deadline.C:
			if done, err := cond(); err != nil || done {
				return err
			}
			return &LimitError{Name: name, On: on, Limit: limit}
		}
	}
}

// BookRoots reads a mark of each book key in one committed view: the root
// revision of a book key, or a subtree mark of a prefix key (ending in "/").
// Marks are compared with ==; equal marks mean the book did not move.
type BookRoots func(keys []string) (map[string]any, bool)

// FollowBooks turns Raft applies into Books wakes until ctx ends. changes is
// the engine's apply signal (it may skip applies); roots reads the current
// root revisions. Every book key the hub's subscribers name is compared to
// the last view seen, so a skipped apply is still found (W1). It never
// decodes a book.
func (h *Hub) FollowBooks(ctx context.Context, changes func() <-chan struct{}, roots BookRoots) {
	last := map[string]any{}
	first := true
	for {
		changed := changes()
		keys := h.bookKeys()
		if now, ok := roots(keys); ok {
			var moved []string
			for _, k := range keys {
				if v, seen := last[k]; !seen || v != now[k] {
					if seen || !first {
						moved = append(moved, k)
					}
					last[k] = now[k]
				}
			}
			first = false
			if len(moved) != 0 {
				h.Notify(Books, moved...)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// bookKeys is every book key a subscriber names. A subscriber that names no
// key (any book) gets a wake whenever one of the others moves; it cannot
// make FollowBooks read every book.
func (h *Hub) bookKeys() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	set := map[string]struct{}{}
	for s := range h.subs {
		for _, src := range s.on {
			if src.Kind == Books {
				for _, k := range src.Keys {
					set[k] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
