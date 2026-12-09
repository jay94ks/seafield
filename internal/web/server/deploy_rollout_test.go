// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"testing"

	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A deploy is applied when sfcd takes begin-app, but "배포 완료" waits for
// the app operation: the op shows rollout applying, and the watcher round
// settles it and tells the user once.
func TestDeployRolloutTellsWhenTheOperationSettles(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	box, _ := seal.Open(t.TempDir(), bytes.Repeat([]byte{3}, seal.KeySize))
	f.srv.opt.Seal = box
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000f1", true, true)
	_, out := f.do("GET", "/api/v1/t/shop/apps", nil)
	app := out["items"].([]any)[0].(map[string]any)["app"].(string)
	_, out = f.do("GET", "/api/v1/t/shop/apps/"+app+"/source", nil)
	doc := out["yaml"].(string) + "\n# rollout\n"
	code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": opA, "yaml": doc})
	op := out["op"].(map[string]any)
	if code != 200 || op["state"] != "applied" || op["rollout"].(map[string]any)["state"] != rolloutApplying {
		t.Fatalf("deploy: %d %v", code, out)
	}
	admin := adminID(t, f)
	if got := notes(t, f, admin, NotifyDeployDone); len(got) != 0 {
		t.Fatalf("told before the operation settled: %v", got)
	}
	ws, err := f.srv.watchSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.srv.rolloutPoll(t.Context(), ws)
	_, out = f.do("GET", "/api/v1/ops/"+opA, nil)
	if r := out["op"].(map[string]any)["rollout"].(map[string]any); r["state"] != rolloutSucceeded {
		t.Fatalf("rollout: %v", r)
	}
	f.srv.rolloutPoll(t.Context(), ws)
	if got := notes(t, f, admin, NotifyDeployDone); len(got) != 1 {
		t.Fatalf("deploy-done: %v", got)
	}
	if rows, _ := f.store.ListPendingRollouts(); len(rows) != 0 {
		t.Fatalf("index left: %v", rows)
	}
}

func TestRolloutOf(t *testing.T) {
	op := func(id, status string, failed bool) sfc.AppView {
		var v sfc.AppView
		v.Operation.ID, v.Operation.Status, v.Operation.Failed = id, status, failed
		return v
	}
	for _, c := range []struct {
		v     sfc.AppView
		found bool
		want  string
	}{
		{op("u1", "Applying", false), true, rolloutApplying},
		{op("u1", "Verifying", false), true, rolloutApplying},
		{op("u1", "Succeeded", false), true, rolloutSucceeded},
		{op("u1", "Closed", true), true, rolloutFailed},
		{op("u1", "Failed", false), true, rolloutFailed},
		{op("u2", "Applying", false), true, rolloutSuperseded},
		{sfc.AppView{}, false, rolloutGone},
	} {
		if got, _ := rolloutOf(c.v, c.found, "u1"); got != c.want {
			t.Errorf("%+v: %s, want %s", c.v.Operation, got, c.want)
		}
	}
}

func TestSubmitterName(t *testing.T) {
	names := map[string]string{"7e709ea6": "qa"}
	for by, want := range map[string]string{"7e709ea6": "qa", "user/7e709ea6": "qa", "user/other": "user/other", "": ""} {
		if got := submitterName(names, by); got != want {
			t.Errorf("%q: %q, want %q", by, got, want)
		}
	}
}

// A node that left the cluster keeps its node-summary row (sfcd), but the
// home tile does not count it (qa4: retired jay1 in "4 / 6").
func TestHomeNodeTilesSkipLeftNodes(t *testing.T) {
	rows := []summaryView{{Node: "a", State: "ready"}, {Node: "b", State: "unready"}, {Node: "jay1", State: "retired"}, {Node: "c", State: "removed"}}
	nodes, res := homeNodeTiles(rows, true)
	if *nodes.Total != 2 || *nodes.Ready != 1 || *nodes.Warnings != 1 || nodes.FirstReason.Node != "b" || res.Nodes != 2 {
		t.Fatalf("tiles: %+v %+v", nodes, res)
	}
}
