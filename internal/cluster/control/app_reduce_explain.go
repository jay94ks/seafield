// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
)

// ExplainAppReduce replays an app progress report on s (the local view) and
// names why the reducer gave a code that carries no reason: the refusal text,
// or the check that made the app book refuse its own checkpoint. It decides
// nothing: the result in the log is the one the cluster committed.
func (p Policy) ExplainAppReduce(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceAppProgressStep(s, cmd)
	switch {
	case code == state.Applied:
		// The reducer applies; the FSM's module step also validates the
		// resulting books and the patch, and refuses there (item 3 of 0.2.0:
		// the node's replay and the FSM must give one verdict).
		check := ""
		validate := func(before, after state.State, c state.Command) error {
			var err error
			check, err = p.ValidateManagedStage(before, after, c)
			return err
		}
		if stage := state.ExplainModule(s, cmd, validate, p.Reduce, p.AdmitAppPatch); stage != "" {
			if check != "" {
				stage += " (" + check + ")"
			}
			return "the reducer applies, but the FSM's module step refuses at " + stage
		}
		return "the report applies on this server's view now"
	case why != "":
		return fmt.Sprintf("code=%d book check %s", code, why)
	case code == state.NotMet:
		return fmt.Sprintf("code=%d %s", code, string(writes[""]))
	}
	return fmt.Sprintf("code=%d (no reason from the reducer)", code)
}

// note records why a reducer step is about to refuse, for the log and for
// ExplainAppReduce. The first note wins (the check that stopped the report).
// It never changes a verdict.
func (p Policy) note(why string) {
	if p.why != nil && *p.why == "" {
		*p.why = why
	}
}

var appRefusalSaid struct {
	sync.Mutex
	last map[string]string
}

// noteAppProgressRefusal logs, on the node applying the entry, why an app
// progress report did not apply: once per change of the reason for a
// (tenant, app, action, key), so a repeating report is one line. A reducer
// that gave no reason through Refuse or note says so. Node-local; the result
// committed to the log is unchanged.
func noteAppProgressRefusal(index uint64, cmd state.Command, code state.Code, why string, writes map[string][]byte) {
	if code == state.Applied || code == 1 {
		return // a race loser is not a refusal to explain
	}
	var r AppProgress
	if canonical([]byte(cmd.Value), &r) != nil {
		return
	}
	if why == "" {
		why = string(writes[""])
	}
	if why == "" {
		why = "the reducer gave no reason"
	}
	key := r.Tenant + "/" + r.App + "/" + r.Action + "/" + r.Key
	reason := fmt.Sprintf("code=%d %s", code, why)
	appRefusalSaid.Lock()
	if appRefusalSaid.last == nil || len(appRefusalSaid.last) > 4096 {
		appRefusalSaid.last = map[string]string{}
	}
	same := appRefusalSaid.last[key] == reason
	appRefusalSaid.last[key] = reason
	appRefusalSaid.Unlock()
	if !same {
		logsub.Infof(logsub.Engine, "entry %d: app progress %s refused (app_revision=%d root_revision=%d): %s", index, key, r.Expected, r.RootRevision, reason)
	}
}

// noteAt is a bare refusal that names where it came from (file:line of the
// caller) so the log can say which check refused. Never changes the code.
func (p Policy) noteAt(code state.Code) (map[string][]byte, state.Code) {
	if p.why != nil && *p.why == "" {
		_, file, line, _ := runtime.Caller(1)
		if i := strings.LastIndex(file, "/"); i >= 0 {
			file = file[i+1:]
		}
		*p.why = fmt.Sprintf("refused without a reason at %s:%d", file, line)
	}
	return nil, code
}
