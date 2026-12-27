// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A pause is its own mark: it leaves a cordon alone, and both resume-node
// and the server's own report lift it.
func TestNodePauseIsItsOwnMarkAndTheNodeLiftsIt(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageMembers)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	members, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	configuration := lifecycle.Configuration{Index: 1, Members: []lifecycle.Member{{ID: "node-a", Key: f.p.TrustRoot, Voter: true}}}
	nodeCoreReport(t, f, MemberReport{Action: "configuration", Node: "node-a", Expected: members.Revision, Configuration: &configuration}, state.Applied)
	managedDNSChange(t, f, "cordon", "cordon-node", 0, NodeSelection{ID: "node-a"}, state.Applied)
	pauseChange(t, f, "pause", "pause-node", 0, NodePauseChange{ID: "node-a", Hold: true}, state.Applied)
	read := func() (bool, bool, uint64, uint64) {
		d, err := f.p.Members(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return d.Pause("node-a").Enabled, d.Cordon("node-a").Enabled, d.Pause("node-a").Revision, d.Revision
	}
	paused, cordoned, _, revision := read()
	if !paused || !cordoned {
		t.Fatal("pause or cordon missing", paused, cordoned)
	}
	nodeCoreReport(t, f, MemberReport{Action: PauseLiftAction, Node: "node-a", Expected: revision}, state.Applied)
	paused, cordoned, rev, _ := read()
	if paused || !cordoned || rev != 2 {
		t.Fatal("the lift must end the pause only", paused, cordoned, rev)
	}
	pauseChange(t, f, "pause-again", "pause-node", 2, NodePauseChange{ID: "node-a"}, state.Applied)
	pauseChange(t, f, "resume", "resume-node", 3, NodeSelection{ID: "node-a"}, state.Applied)
	if paused, cordoned, rev, _ = read(); paused || !cordoned || rev != 4 {
		t.Fatal("resume", paused, cordoned, rev)
	}
}

// pauseChange applies a user operation with the feature the leader adds.
func pauseChange(t *testing.T, f *backupCoreFixture, id, action string, expected uint64, payload any, want state.Code) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: Change{Schema: 1, Principal: "admin", Action: action, Expected: expected, Payload: raw}}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	command, err := op.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	command.Features, err = changeFeatures(op)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != want {
		t.Fatal(id, result, want, err)
	}
	f.s = next
}

// A plan of an entry without app-pause-wait keeps the refusal of a paused
// server: only admitPaused lifts it, and never for a cordoned one.
func TestAdmitPausedLiftsOnlyThePauseRefusal(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageMembers)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	members, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	configuration := lifecycle.Configuration{Index: 1, Members: []lifecycle.Member{{ID: "node-a", Key: f.p.TrustRoot, Voter: true}}}
	nodeCoreReport(t, f, MemberReport{Action: "configuration", Node: "node-a", Expected: members.Revision, Configuration: &configuration}, state.Applied)
	pauseChange(t, f, "pause", "pause-node", 0, NodePauseChange{ID: "node-a"}, state.Applied)
	lifted := func() bool {
		ctx := deployment.PlanningContext{Nodes: map[string]deployment.PlanningNode{"node-a": {Key: f.p.TrustRoot, Draining: true}}}
		if err := f.p.admitPaused(f.s, &ctx); err != nil {
			t.Fatal(err)
		}
		return !ctx.Nodes["node-a"].Draining
	}
	if !lifted() {
		t.Fatal("a paused server still refuses a deploy that waits")
	}
	managedDNSChange(t, f, "cordon", "cordon-node", 0, NodeSelection{ID: "node-a"}, state.Applied)
	if lifted() {
		t.Fatal("a cordon must keep refusing")
	}
}

// The resolve-images report of a deploy that waits for its tags names
// app-pause-wait, so a plan made again during a pause lifts the refusal as
// its begin did; no other action may.
func TestResolveImagesReportCarriesPauseWait(t *testing.T) {
	r := AppProgress{Schema: 1, Action: "resolve-images", RootRevision: 3, PauseWait: true}
	cmd, err := r.Command()
	if err != nil || !cmd.Uses(buildinfo.From(buildinfo.AppPauseWaitV1)) {
		t.Fatal("resolve-images report without the feature", err)
	}
	r.PauseWait = false
	if cmd, err = r.Command(); err != nil || cmd.Uses(buildinfo.From(buildinfo.AppPauseWaitV1)) {
		t.Fatal("feature named without PauseWait", err)
	}
}

// The reason of a refused deploy is committed: an entry without
// app-pause-wait keeps its words, and only a deploy refused for the running
// one is reworded.
func TestRefusedBeginNamesAPauseOnlyWithTheFeature(t *testing.T) {
	f := newBackupCore(t)
	err := errors.New("TAKEOVER_PAST_FIRST_WAVE")
	got, code := f.p.refuseBegin(f.s, state.Command{}, deployment.Inventory{}, err)
	want, wantCode := appRefusal("the deployment cannot begin", err)
	if code != wantCode || !reflect.DeepEqual(got, want) {
		t.Fatal("an entry without the feature changed its words", got, want)
	}
	if other := pausedTakeover(membership.Directory{}, "node-a", err); other != err {
		t.Fatal("another refusal was reworded", other)
	}
	pending := &deployment.InputError{Code: "ORIGINAL_OPERATION_PENDING", Path: "line"}
	if words := pausedTakeover(membership.Directory{}, "node-a", pending).Error(); words != "ORIGINAL_OPERATION_PENDING: line; it waits for paused node node-a: resume it, or deploy again after the pause" {
		t.Fatal(words)
	}
}
