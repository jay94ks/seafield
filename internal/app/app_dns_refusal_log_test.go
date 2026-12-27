// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func TestRefusedNetworkDNSReportIsLoggedOnceAndWhenItEnds(t *testing.T) {
	var out bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&out)
	defer func() { log.SetOutput(prev); log.SetFlags(flags) }()
	r := &Runtime{}
	report := control.NetworkDNSProgress{Source: deployment.ObjectRef{Key: "dns/shop/lan", Revision: 7}, RootRevision: 12}
	answer := func(code state.Code) {
		r.noteNetworkDNSReport(report, &cluster.Committed{Result: state.Result{Code: code}})
	}
	answer(state.ConditionFailed)
	report.RootRevision = 13
	answer(state.ConditionFailed)
	answer(state.Applied)
	answer(state.Applied)
	text := out.String()
	if strings.Count(text, "refused") != 1 || !strings.Contains(text, "condition-failed") || !strings.Contains(text, "apps revision 12") || strings.Count(text, "accepted again") != 1 {
		t.Fatal(text)
	}
}
