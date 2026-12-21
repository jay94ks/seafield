// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// ExportableAction turns the cluster's exportable setting on or off
// (next-version/exportable-flag.md): payload access.ExportPolicyChange,
// Change.Expected the setting's revision it was read at (0 before the first
// change). A catalog action, signed by a system administrator, behind the
// member-exportable-v1 feature, so it commits only once every member has the
// build that checks the setting. While the setting is off (the default) the
// export calls, seal-export and snapshot-export, are refused.
const ExportableAction = "set-exportable"

// Exportable is the committed setting of s: false until an administrator
// turned it on. A state that cannot be read counts as off.
func (p Policy) Exportable(s state.State) bool {
	c, found, err := p.storedCatalog(s)
	return err == nil && found && c.Exportable()
}

// exportableEvents records a change of the setting (exportable-changed): who,
// and the new value. No secret is near it.
func exportableEvents(p Policy, e EventInput, emit eventEmitter) bool {
	if e.Action != ExportableAction || e.Origin == nil || !e.rootChanged() {
		return false
	}
	var v access.ExportPolicyChange
	if canonical(e.Origin.Change.Payload, &v) != nil {
		return true
	}
	detail := e.Base
	eventReason(&detail, *e.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, "exportable "+map[bool]string{true: "on", false: "off"}[v.On]
	detail.Operation = e.Origin.RequestID
	emit("exportable-changed", "cluster", eventlog.Target{}, detail)
	return true
}

// exportableFeature is what a set-exportable entry must name.
func exportableFeature(cmd state.Command) bool {
	return cmd.Uses(buildinfo.From(buildinfo.MemberExportableV1))
}
