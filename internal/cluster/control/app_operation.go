// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
)

type AppOperationRequest struct {
	App, ID    string
	Standalone string `json:",omitempty"`
}

// AppOperationView is an exact operation result, never a live health assertion.
// A missing or collected operation cannot prove that it was never submitted.
type AppOperationView struct {
	Standalone                  string `json:",omitempty"`
	Tenant, App, Deployment, ID string
	Revision                    uint64
	Found, Current              bool
	Operation                   *deployment.OperationSummary `json:",omitempty"`
	// Waiting lists, for a current deploy, the steps no server has started
	// and what each waits on. Status text only; never admission.
	Waiting []string `json:",omitempty"`
	// Failures lists, for a current failed deploy, the Tasks their server
	// will never start and why. Status text only.
	Failures []string `json:",omitempty"`
	// Unknown lists, for a current deploy, the steps whose send is Unknown;
	// resume-app-step resends one of them.
	Unknown []deployment.UnknownStep `json:",omitempty"`
	// TagMoved lists, for a current deploy, the kept services whose image
	// tag moved: re-created (IMAGE_TAG_MOVED), or kept with Refused.
	TagMoved []deployment.TagMove `json:",omitempty"`
	// Stages lists, for a current deploy, the steps whose recorded result is
	// not Applied or whose owner reported a failure (why it is Failed), then
	// the sent steps without a result. Status text only.
	Stages []deployment.StageStatus `json:",omitempty"`
	// StageDetails lists, for a current deploy, every Task and inputs stage's
	// command and result positions. Bindings lists the app's binding sources
	// (the Task and inputs positions each binding is held at). Status text
	// only; they show why a Task is bound where it is.
	StageDetails []deployment.StageDetail `json:",omitempty"`
	Bindings     []AppBindingView         `json:",omitempty"`
}

// AppBindingView is one binding source of the app, for status text only.
type AppBindingView struct {
	Task, Inputs deployment.ObjectRef
	Digest       string
}

func (a Apps) Operation(c access.Catalog, actor, tenant string, q AppOperationRequest) (AppOperationView, error) {
	var out AppOperationView
	if tenant == "" || c.Authorize(actor, tenant, access.Read, "") != nil {
		return out, access.ErrDenied
	}
	if q.Standalone != "" {
		if q.App != "" {
			return out, access.ErrConflict
		}
		scope, ok := a.StandaloneScope(tenant, q.Standalone)
		if !ok {
			return out, nil
		}
		q.App = scope
	}
	if strings.Contains(q.ID, "/") || deployment.ResourceKey("task", tenant, q.App, q.ID) == "" {
		return out, access.ErrConflict
	}
	out.Tenant, out.App, out.ID, out.Standalone = tenant, q.App, q.ID, q.Standalone
	entry, ok := a.entries[appKey(tenant, q.App)]
	if !ok || (entry.Standalone != nil) != (q.Standalone != "") {
		return out, nil
	}
	i := entry.Inventory
	out.Deployment, out.Revision = i.Scope().Deployment, i.Revision()
	summary, found := i.Operation(q.ID)
	if !found && entry.Compacted != nil && entry.Compacted.ID == q.ID {
		summary, found = *entry.Compacted, true
	}
	if found {
		out.Found, out.Operation = true, &summary
		if summary.Reason != "" {
			out.Failures = []string{"the deploy ended while it waited for its image tags (" + summary.Reason + "); the containers before it are still running"}
		}
		active, exists := i.Active()
		out.Current = exists && active.ID == q.ID
		if e, ok := i.Execution(); out.Current && ok {
			out.Waiting = e.Waiting(uint64(time.Now().Unix()), 8)
			out.Failures = e.Failures(8)
			out.Unknown = e.UnknownSteps()
			out.TagMoved = e.TagMoves()
			out.Stages = e.StageStatuses(32)
			out.StageDetails = e.StageDetails()
			for _, source := range a.sources {
				if b, ok := a.binding(source.Digest); ok && b.Needs().Use.Tenant == tenant && b.Needs().Use.App == q.App {
					out.Bindings = append(out.Bindings, AppBindingView{Task: source.Task, Inputs: source.Inputs, Digest: hex.EncodeToString(source.Digest[:8])})
				}
			}
		}
	}
	return out, nil
}
