// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// fixtureFacts makes the task fixtures commit the observation-facts
// activation before their first app (set by a test, not run in parallel).
var fixtureFacts bool

func (f *backupCoreFixture) activateFacts(want state.Code) state.Command {
	f.t.Helper()
	r := AppFactsReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(f.node.Public().(ed25519.PublicKey)), Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, AppFactsReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != want {
		f.t.Fatal("activation", res.Code, want, err)
	}
	f.s = next
	return cmd
}

func TestAppFactsActivationIsOnceAndNeedsTheFeature(t *testing.T) {
	f := newBackupCore(t)
	if AppFactsActive(f.s) {
		t.Fatal("active before the activation")
	}
	r := AppFactsReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(f.node.Public().(ed25519.PublicKey)), Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, AppFactsReportBytes(r))
	cmd, _ := r.Command()
	cmd.Features = buildinfo.Features{}
	cmd.RequestID = state.ReportRequestID(cmd)
	if f.p.AdmitModule(f.s, cmd) {
		t.Fatal("an activation without the feature was admitted")
	}
	f.activateFacts(state.Applied)
	if !AppFactsActive(f.s) {
		t.Fatal("not active after the activation")
	}
	r.At = 11
	r.Signature = ed25519.Sign(f.node, AppFactsReportBytes(r))
	again, _ := r.Command()
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, again, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	_ = next
	if err != nil || res.Code == state.Applied {
		t.Fatal("a second activation applied", res.Code, err)
	}
}

// With the activation committed a new run is fact-only and an app whose
// checks keep running does not commit: the repeated re-reports are renewals.
func TestFactOnlyRunIsIdleInRaft(t *testing.T) {
	fixtureFacts = true
	defer func() { fixtureFacts = false }()
	f, o, _ := observedTaskFixture(t, "local")
	apps, _ := f.p.Apps(f.s)
	execution, _ := apps.Execution("tenant", "source-app")
	if !execution.Facts() || !o.Facts {
		t.Fatal("a run begun after the activation is not fact-only")
	}
	renewals := 0
	before := f.s.Index()
	for i := 0; i < 20; i++ {
		next := o
		next.Sequence += uint64(i + 1)
		next.At += uint64(100 * (i + 1))
		next.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(next))
		stage, _ := execution.Stage(next.Key)
		if observationRenewalOf(stage.Observation, next) {
			renewals++
		}
	}
	if renewals != 20 || f.s.Index() != before {
		t.Fatal("unchanged fact-only observations are not all renewals", renewals)
	}
}

func observationRenewalOf(stored *deployment.Observation, next deployment.Observation) bool {
	return stored != nil && !stored.Expired && deployment.ObservationRenews(*stored, next)
}

// A run open before the activation keeps the old rules after it, and the
// activation changes no other book.
func TestOpenRunKeepsOldFormAcrossActivation(t *testing.T) {
	f, o, _ := observedTaskFixture(t, "local")
	if o.Facts {
		t.Fatal("fixture run began fact-only without an activation")
	}
	appsBefore, _ := f.p.Apps(f.s)
	before, _ := appsBefore.Execution("tenant", "source-app")
	rowsBefore := f.s.Objects("")
	f.activateFacts(state.Applied)
	appsAfter, _ := f.p.Apps(f.s)
	after, ok := appsAfter.Execution("tenant", "source-app")
	if !ok || after.Facts() || before.Facts() {
		t.Fatal("an open run changed form at the activation")
	}
	for key, row := range rowsBefore {
		if strings.HasPrefix(key, AppFactsKey) || strings.HasPrefix(key, state.FeaturesUsedKey) || strings.HasPrefix(key, "control/state") {
			continue
		}
		if got := f.s.Object(key); got.Value != row.Value {
			t.Fatal("activation changed an unrelated row", key)
		}
	}
}
