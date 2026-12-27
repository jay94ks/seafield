// SPDX-License-Identifier: Apache-2.0

package api

// WebHandover names one hand-over to the automatic response that the web took
// over. App is the standalone's name for a standalone container, Target
// the task, Node the server that handed it over, At the event's time in
// milliseconds or 0 for the hand-over standing now.
type WebHandover struct {
	Kind, Tenant, App, Target, Node string
	At                              uint64 `json:",omitempty"`
}

// WebHandoverStartGaveUp is the only kind.
const WebHandoverStartGaveUp = "task-start-gave-up"

func (q WebHandover) Valid() bool {
	return q.Kind == WebHandoverStartGaveUp && q.Tenant != "" && len(q.Tenant) <= 64 && q.App != "" && len(q.App) <= 128 &&
		q.Target != "" && len(q.Target) <= 256 && q.Node != "" && len(q.Node) <= 128
}

// WebHandoverAnswer is the same for a first and a repeated call, and when the
// hand-over is already over.
type WebHandoverAnswer struct {
	Node string
}

// WebHandoverTakenMethod is answered by the named server, from the web's own
// sfcd only (feature member-web-daemon-v1).
var WebHandoverTakenMethod = Method[WebHandover, WebHandoverAnswer]{Name: "web-handover-taken"}
