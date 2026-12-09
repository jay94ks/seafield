// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// problems is the R18 problems table (18-sfcd-structure.md 2.5, diagnostics
// C3): each failing loop step by name, kept in memory only. A step logs one
// line when it starts failing or its cause changes, again every
// stillFailingEvery while the same cause stays, and once when it clears.
// Logging only on change left a long stall as one line at its start, and a
// silent retry left nothing at all (R18 F7). Step names are the wait.Loop
// step names, the ones node inspect waits shows.
type problems struct {
	mu   sync.Mutex
	open map[problemKey]*problem
	now  func() time.Time
}

type problemKey struct{ loop, step string }

// problem is one open entry. First is when this cause was first seen; a
// different cause starts a new entry.
type problem struct {
	Loop, Step  string
	Error       string
	First, Last time.Time
	Count       uint64
	logged      time.Time
}

// stillFailingEvery is how often an unchanged failure is logged again.
const stillFailingEvery = 10 * time.Minute

// problemTextMax cuts an error in the log; the entry keeps the full text.
const problemTextMax = 2048

// problemTextInspectFit is how far topic problems cuts each error when the
// whole table does not fit the reply.
const problemTextInspectFit = 256

func (p *problems) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// observe records one run of step in loop: err nil clears its entry.
func (p *problems) observe(sub logsub.Sub, loop, step string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	key := problemKey{loop, step}
	cur := p.open[key]
	if err == nil {
		if cur != nil {
			logsub.Infof(sub, "%s: %s recovered after %s", loop, step, now.Sub(cur.First).Round(time.Second))
			delete(p.open, key)
		}
		return
	}
	text := err.Error()
	switch {
	case cur == nil || cur.Error != text:
		if p.open == nil {
			p.open = map[problemKey]*problem{}
		}
		cur = &problem{Loop: loop, Step: step, Error: text, First: now, logged: now}
		p.open[key] = cur
		logsub.Warnf(sub, "%s: %s failed, retrying: %s", loop, step, cutProblem(text))
	case now.Sub(cur.logged) >= stillFailingEvery:
		cur.logged = now
		logsub.Warnf(sub, "%s: %s still failing since %s (%s): %s", loop, step, cur.First.UTC().Format(time.RFC3339), now.Sub(cur.First).Round(time.Second), cutProblem(text))
	}
	cur.Last = now
	cur.Count++
}

// failing reports whether step in loop has an open entry: its last run
// failed and nothing has cleared it since.
func (p *problems) failing(loop, step string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, open := p.open[problemKey{loop, step}]
	return open
}

// list is the open entries by loop and step, for diagnostics.
func (p *problems) list() []problem {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]problem, 0, len(p.open))
	for _, e := range p.open {
		out = append(out, *e)
	}
	slices.SortFunc(out, func(a, b problem) int {
		return cmp.Or(cmp.Compare(a.Loop, b.Loop), cmp.Compare(a.Step, b.Step))
	})
	return out
}

func cutProblem(text string) string {
	if len(text) > problemTextMax {
		return text[:problemTextMax] + "..."
	}
	return text
}

// inspectProblems is topic problems: the open entries of the table, fit in
// maxBytes. When they do not fit, every error is cut to
// problemTextInspectFit first, then entries are left off the end and
// counted in Omitted: many failing steps at once is when this topic is read.
func (r *Runtime) inspectProblems(node string, maxBytes int) api.InspectProblems {
	out := api.InspectProblems{Schema: 1, Node: node}
	for _, e := range r.problems.list() {
		out.Problems = append(out.Problems, api.InspectProblem{Loop: e.Loop, Step: e.Step, Error: cutProblem(e.Error), First: unixMilli(e.First), Last: unixMilli(e.Last), Count: e.Count})
	}
	size := func() int { raw, _ := json.Marshal(out); return len(raw) }
	if size() <= maxBytes {
		return out
	}
	for i := range out.Problems {
		if text := out.Problems[i].Error; len(text) > problemTextInspectFit {
			out.Problems[i].Error = text[:problemTextInspectFit] + "..."
		}
	}
	for size() > maxBytes && len(out.Problems) > 0 {
		out.Problems = out.Problems[:len(out.Problems)-1]
		out.Omitted++
	}
	return out
}
