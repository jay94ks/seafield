// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// VPSCreateTimeoutAction sets how long a VPS create may take: payload
// access.VPSPolicyChange, Change.Expected the setting's revision it was read
// at. A catalog action of a system administrator behind
// member-vps-create-timeout-v1.
const VPSCreateTimeoutAction = "set-vps-create-timeout"

// VPSCreateWait is the committed wait of s, or the default when the catalog
// has no setting. A catalog that cannot be read is an error, never the
// default: a shorter wait than the one set would delete a server too early.
func (p Policy) VPSCreateWait(s state.State) (time.Duration, error) {
	c, found, err := p.storedCatalog(s)
	if err != nil {
		return 0, fmt.Errorf("vps create wait: %w", err)
	}
	if !found {
		return 0, errors.New("vps create wait: no catalog")
	}
	return c.VPS().CreateWait(), nil
}

// vpsCreateTimeoutEvents records a change of the setting.
func vpsCreateTimeoutEvents(e EventInput, emit eventEmitter) bool {
	if e.Action != VPSCreateTimeoutAction || e.Origin == nil || !e.rootChanged() {
		return false
	}
	var v access.VPSPolicyChange
	if canonical(e.Origin.Change.Payload, &v) != nil {
		return true
	}
	detail := e.Base
	eventReason(&detail, *e.Origin)
	value := "default"
	if v.CreateMinutes != 0 {
		value = strconv.FormatUint(uint64(v.CreateMinutes), 10) + "m"
	}
	detail.OperatorReason, detail.Reason = detail.Reason, "vps create timeout "+value
	detail.Operation = e.Origin.RequestID
	emit("vps-create-timeout-changed", "cluster", eventlog.Target{}, detail)
	return true
}

// vpsCreateTimeoutFeature is what a set-vps-create-timeout entry must name.
func vpsCreateTimeoutFeature(cmd state.Command) bool {
	return cmd.Uses(buildinfo.From(buildinfo.MemberVPSCreateTimeoutV1))
}
