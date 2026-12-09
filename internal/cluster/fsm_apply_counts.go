// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
)

// applyCountEvery is how often the FSM logs what it applied. An idle lab
// cluster committed one entry every ~11s and nothing read-only could say
// which (2026-11-30); one info line per period answers it.
const applyCountEvery = 5 * time.Minute

// applyLabelValueMax is the largest command value applyLabel decodes to find
// its action. Larger values are counted without one.
const applyLabelValueMax = 16 << 10

// applyCounts tallies applied commands by kind, actor class, key prefix and
// change action. It holds no values, only these labels. Guarded by fsm.mu.
type applyCounts struct {
	since time.Time
	n     map[string]int
}

// applyLabel names a command without its value: kind, the actor before its
// first '/', the key's first two path parts, and a module change's action.
func applyLabel(c state.Command) string {
	actor, _, _ := strings.Cut(c.Actor, "/")
	parts := strings.SplitN(c.Key, "/", 3)
	key := parts[0]
	if len(parts) > 1 {
		key += "/" + parts[1]
	}
	label := fmt.Sprintf("kind=%d actor=%s key=%s", c.Kind, actor, key)
	// A change carries Action at the top; a signed user operation inside
	// Change.
	var change struct {
		Action string
		Change struct{ Action string }
	}
	// Only small values are decoded for the label: the FSM must not parse a
	// large upload or checkpoint a second time just to name it.
	if c.Kind != state.Mutate && len(c.Value) <= applyLabelValueMax && json.Unmarshal([]byte(c.Value), &change) == nil {
		action := change.Action
		if action == "" {
			action = change.Change.Action
		}
		if action != "" && len(action) <= 64 {
			label += " action=" + action
		}
	}
	return label
}

// add counts c and returns the line to log once a period has passed.
func (a *applyCounts) add(c state.Command, now time.Time) string {
	if a.n == nil {
		a.n, a.since = map[string]int{}, now
	}
	a.n[applyLabel(c)]++
	if now.Sub(a.since) < applyCountEvery {
		return ""
	}
	line := a.line(now)
	a.n, a.since = map[string]int{}, now
	return line
}

func (a *applyCounts) line(now time.Time) string {
	labels := make([]string, 0, len(a.n))
	total := 0
	for l, n := range a.n {
		labels = append(labels, l)
		total += n
	}
	sort.Slice(labels, func(i, j int) bool {
		if a.n[labels[i]] != a.n[labels[j]] {
			return a.n[labels[i]] > a.n[labels[j]]
		}
		return labels[i] < labels[j]
	})
	if len(labels) > 12 {
		labels = labels[:12]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "raft applies: %d in %s", total, now.Sub(a.since).Round(time.Second))
	for _, l := range labels {
		fmt.Fprintf(&b, "; %d× %s", a.n[l], l)
	}
	return b.String()
}

func logApplyCounts(line string) {
	if line != "" {
		logsub.Infof(logsub.Raft, "%s", line)
	}
}
