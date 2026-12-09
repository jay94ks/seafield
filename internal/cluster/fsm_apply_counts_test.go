// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Labels carry kind, actor class, key prefix and action, never the value;
// the line comes once a period, most frequent first.
func TestApplyCountsLabelsAndPeriod(t *testing.T) {
	op := state.Command{Kind: state.Module, Actor: "user/admin", Key: "control/resources", Value: `{"Schema":1,"Change":{"Action":"set-quota","Payload":{"secret":"x"}}}`}
	report := state.Command{Kind: state.ModuleReport, Actor: "node/jay2", Key: "control/apps/x", Value: `{"Action":"app-observation"}`}
	if got := applyLabel(op); got != "kind=3 actor=user key=control/resources action=set-quota" {
		t.Fatal(got)
	}
	if got := applyLabel(report); strings.Contains(got, "jay2") || !strings.Contains(got, "action=app-observation") {
		t.Fatal(got)
	}
	big := state.Command{Kind: state.ModuleUpload, Actor: "user/admin", Key: "control/apps/x", Value: `{"Action":"upload","Data":"` + strings.Repeat("a", applyLabelValueMax) + `"}`}
	if got := applyLabel(big); strings.Contains(got, "action=") {
		t.Fatal("decoded a large value for its label", got)
	}
	var a applyCounts
	start := time.Unix(1000, 0)
	if a.add(report, start) != "" || a.add(report, start.Add(time.Minute)) != "" || a.add(op, start.Add(2*time.Minute)) != "" {
		t.Fatal("logged before the period")
	}
	line := a.add(report, start.Add(applyCountEvery))
	if !strings.HasPrefix(line, "raft applies: 4 in 5m0s; 3× kind=5 actor=node") || strings.Contains(line, "secret") {
		t.Fatal(line)
	}
	if len(a.n) != 0 {
		t.Fatal("counts not reset")
	}
}
