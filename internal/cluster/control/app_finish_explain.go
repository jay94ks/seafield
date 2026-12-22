// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// ExplainAppFinish replays the finish branch of reduceAppProgress on s and
// names the check that refuses r, or "" when it applies. Local diagnostics
// only: it reads s and never changes it.
func (p Policy) ExplainAppFinish(s state.State, r AppProgress) string {
	a, err := p.Apps(s)
	if err != nil {
		return "APPS_UNREADABLE"
	}
	entry, ok := a.lookup(appKey(r.Tenant, r.App))
	switch {
	case !ok:
		return "APP_MISSING"
	case entry.Inventory.Revision() != r.Expected:
		return "INVENTORY_REVISION"
	}
	e, ok := entry.Inventory.Execution()
	switch {
	case !ok:
		return "NO_EXECUTION"
	case e.ActiveOperation() != r.Operation:
		return "OPERATION"
	case r.At < uint64(entry.Origin.At):
		return "CLOCK_BEFORE_ORIGIN"
	}
	e, err = e.Finish(e.Revision(), r.At)
	if err != nil {
		return "FINISH_" + inputCode(err)
	}
	if _, err = p.Volumes(s); err != nil {
		return "VOLUMES_UNREADABLE"
	}
	if _, err = p.advanceAppInventory(s, entry.Inventory, e); err != nil {
		return advanceRefusal(err, e)
	}
	return ""
}

// inputCode is a deployment input error's fixed code, or "REFUSED".
// advanceRefusal names an inventory advance refusal; an execution that
// fails its own stored checks also names the failing check
// (Execution.ValidateRefusal).
func advanceRefusal(err error, next deployment.Execution) string {
	code := inputCode(err)
	if !strings.HasPrefix(code, "ADVANCE_") {
		code = "ADVANCE_" + code
	}
	if code == "ADVANCE_INVALID_EXECUTION" {
		code += " " + next.ValidateRefusal()
	}
	return code
}

func inputCode(err error) string {
	var input *deployment.InputError
	if errors.As(err, &input) {
		return input.Code
	}
	return "REFUSED"
}

// ExplainAppObserve names why an observe report is refused on s, the same
// way the reducer checks it: the report envelope, the app's operation, then
// the execution's named observation check (deployment.ObserveRefusal), then
// the inventory advance. "" means s would accept it.
func (p Policy) ExplainAppObserve(s state.State, r AppProgress) string {
	if r.Action != "observe" || r.Observation == nil {
		return "NOT_OBSERVE"
	}
	cmd, err := r.Command()
	if err != nil {
		return "REPORT_UNRESOLVED"
	}
	if _, err = p.appProgress(s, cmd); err != nil {
		return "REPORT_INVALID"
	}
	a, err := p.Apps(s)
	if err != nil {
		return "APPS_UNREADABLE"
	}
	entry, ok := a.lookup(appKey(r.Tenant, r.App))
	switch {
	case !ok:
		return "APP_MISSING"
	case r.Expected > entry.Inventory.Revision():
		return "REVISION_AHEAD"
	}
	e, ok := entry.Inventory.Execution()
	switch {
	case !ok:
		return "NO_EXECUTION"
	case e.ActiveOperation() != r.Operation:
		return "OPERATION"
	case r.At < uint64(entry.Origin.At):
		return "CLOCK_BEFORE_ORIGIN"
	}
	if why := e.ObserveRefusal(e.Revision(), *r.Observation, r.At); why != "" {
		return "OBSERVE_" + why
	}
	next, err := e.Observe(e.Revision(), *r.Observation, r.At)
	if err != nil {
		return "OBSERVE_" + inputCode(err)
	}
	if _, err = p.advanceAppInventory(s, entry.Inventory, next); err != nil {
		return advanceRefusal(err, next)
	}
	return ""
}

// ExplainAppChange names why a user change of the apps book was found
// Invalid, replayed on the local view: the book as it is now fails a
// checkpoint check (then every app change and report is refused until it is
// fixed), or the change's own payload fails. It is "" when neither is found.
func ExplainAppChange(p Policy, s state.State, op UserOperation) string {
	current, err := p.Current(s)
	if err != nil {
		return "POLICY_UNREADABLE"
	}
	if _, err := current.Catalog(s); err != nil {
		return "CATALOG_UNREADABLE"
	}
	a, err := current.Apps(s)
	if err != nil {
		var named invariantFailure
		if errors.As(err, &named) {
			return "BOOK_UNREADABLE " + string(named)
		}
		return "BOOK_UNREADABLE"
	}
	if w, why := current.appsCheckpointBody(s, a, uint64(op.At)); why != "" {
		return "BOOK_" + why
	} else {
		root, err := json.Marshal(w.Root)
		if err != nil {
			return "BOOK_SPLIT"
		}
		if _, _, err := splitCheckpoint(root); err != nil {
			return "BOOK_SPLIT"
		}
		for _, key := range w.Changed {
			if _, _, err := splitCheckpoint(w.Rows[key]); err != nil {
				return "BOOK_SPLIT"
			}
		}
	}
	if op.Change.Action == "begin-app-upload" {
		var v AppUploadBegin
		if canonical(op.Change.Payload, &v) != nil {
			return "UPLOAD_PAYLOAD"
		}
		if _, err := deployment.NewUpload(v.Tenant, v.App, v.Deployment, op.Change.Principal, v.ID, v.Length, v.Digest); err != nil {
			return "UPLOAD_SHAPE: " + err.Error()
		}
	}
	return ""
}

// ExplainAppStageStep names why a prepare or send report is refused on s, in
// the reducer's order: envelope, stage digest, operation, retirement and the
// step grant, then the execution's own check, then the inventory advance.
// "" means s would accept it.
func (p Policy) ExplainAppStageStep(s state.State, r AppProgress) string {
	if r.Action != "prepare" && r.Action != "send" {
		return "NOT_STAGE_STEP"
	}
	cmd, err := r.Command()
	if err != nil {
		return "REPORT_UNRESOLVED"
	}
	if _, err = p.appProgress(s, cmd); err != nil {
		return "REPORT_INVALID"
	}
	a, err := p.Apps(s)
	if err != nil {
		return "APPS_UNREADABLE"
	}
	entry, ok := a.lookup(appKey(r.Tenant, r.App))
	switch {
	case !ok:
		return "APP_MISSING"
	case r.Expected > entry.Inventory.Revision():
		return "REVISION_AHEAD"
	}
	e, ok := entry.Inventory.Execution()
	switch {
	case !ok:
		return "NO_EXECUTION"
	case e.StageDigest(r.Key) != r.Stage:
		return "STAGE_DIGEST"
	case e.ActiveOperation() != r.Operation:
		return "OPERATION"
	case r.At < uint64(entry.Origin.At):
		return "CLOCK_BEFORE_ORIGIN"
	}
	c, err := p.Catalog(s)
	if err != nil {
		return "CATALOG_UNREADABLE"
	}
	if _, retiring := entry.Inventory.Retirement(); retiring && !(r.Action == "prepare" && e.ReplacementAllows(r.Key)) {
		return "RETIRING"
	}
	if p.authorizeAppStep(s, c, entry, e, r.Key) != nil {
		return "STEP_NOT_AUTHORIZED"
	}
	if r.Action == "send" {
		if stage, ok := e.Stage(r.Key); !ok || !stage.Sendable() {
			return "SEND_NOT_SENDABLE"
		}
		e, _, err = e.Send(c, e.Revision(), r.Key, r.At)
	} else {
		if why := e.PrepareRefusal(r.Key); why != "" {
			return "PREPARE_" + why
		}
		e, _, err = e.Prepare(c, e.Revision(), r.Key, s.Object(r.Key), r.At)
	}
	if err != nil {
		return strings.ToUpper(r.Action) + "_" + inputCode(err)
	}
	if _, err = p.advanceAppInventory(s, entry.Inventory, e); err != nil {
		return advanceRefusal(err, e)
	}
	if now := s.Object(AppsKey).Revision; now != r.RootRevision {
		// Every check passes on the current view: the report was planned on
		// an older apps book revision (the entry's CAS).
		return fmt.Sprintf("ROOT_REVISION_MOVED(planned=%d now=%d)", r.RootRevision, now)
	}
	return ""
}
