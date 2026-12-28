// SPDX-License-Identifier: Apache-2.0

//go:build linux

package clusterfixture

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/tests/enginefake"
)

// volumeFile writes a file into the app's volume and returns a check that it
// is still there.
func (p *prod) volumeFile() (kept func(when string)) {
	p.t.Helper()
	var path string
	for _, n := range p.c.Nodes {
		for _, dir := range n.Engine.Mountpoints(nil) {
			path = filepath.Join(dir, "kept")
		}
	}
	if path == "" {
		p.t.Fatal("the app has no volume")
	}
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		p.t.Fatal(err)
	}
	return func(when string) {
		p.t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != "data" {
			p.t.Fatal(when, ": the volume lost its data: ", err)
		}
	}
}

// A deploy that changes only what a running container takes (its limits)
// ends for a service with a volume, in the same container, and so do the
// deploys and the down after it.
func TestLimitsOfAServiceWithAVolumeChangeInPlace(t *testing.T) {
	p := startProd(t)
	container := func() []string {
		var ids []string
		for _, n := range p.c.Nodes {
			ids = append(ids, n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/scheduler"})...)
		}
		return ids
	}
	before := container()
	kept := p.volumeFile()
	p.must("limits", shape{Image: "a", Limits: true})
	p.must("back", shape{Image: "a"})
	p.must("limits-again", shape{Image: "a", Limits: true})
	if after := container(); len(before) != 1 || !slices.Equal(before, after) {
		t.Fatal("the container was replaced: ", before, after)
	}
	p.restart("restart")
	p.answersAll("restart")
	p.down("down")
	kept("down")
	p.must("again", shape{Image: "b"})
	p.must("limits-then-image", shape{Image: "b", Limits: true})
	p.must("image", shape{Image: "a", Limits: true})
	kept("the deploys after the down")
}

// An `app down` ends after the engine refused a change of a running
// container's limits, for a service with a volume: the change away from the
// values it was created with, and the change back to them. The volume keeps
// its data.
func TestDownEndsAfterRefusedLimitsOfAServiceWithAVolume(t *testing.T) {
	p := startProd(t)
	kept := p.volumeFile()
	var refuse atomic.Bool
	var refused atomic.Int32
	for _, n := range p.c.Nodes {
		n.Engine.SetFault(func(method, path string) enginefake.Fault {
			if refuse.Load() && method == "POST" && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/update") {
				refused.Add(1)
				return enginefake.FailBefore
			}
			return enginefake.NoFault
		})
	}
	check := func(id string, s shape) {
		t.Helper()
		before := refused.Load()
		refuse.Store(true)
		if got := p.deploy(id, s, 40*time.Second); got == id+" Succeeded" {
			t.Fatal("the deploy ended although the engine refuses the change: ", got)
		}
		if refused.Load() == before {
			t.Fatal("the engine was not asked to change the container: ", id)
		}
		p.down("down-" + id)
		refuse.Store(false)
		for i, n := range p.c.Nodes {
			if left := n.Engine.Containers(nil); len(left) != 0 {
				t.Error("containers left after down on node ", i, left)
			}
		}
		kept("down-" + id)
	}
	check("raised", shape{Image: "a", Limits: true})
	p.must("again", shape{Image: "a"})
	p.must("limits", shape{Image: "a", Limits: true})
	check("returned", shape{Image: "a"})
	p.must("last", shape{Image: "b"})
	kept("the deploy after the downs")
}

// A deploy that stopped on an older build at such a change, and the `app
// down` after it, end once the servers run this build. The volume keeps its
// data and the app is deployed again.
//
// SFC_OLD_BUILD is this package's test binary built from the older version
// (go test -c).
func TestRestartEndsTheDownOfAStuckVolumeSettingsDeploy(t *testing.T) {
	old := os.Getenv("SFC_OLD_BUILD")
	if old == "" {
		t.Skip("set SFC_OLD_BUILD to run against an older build")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx, func(n *Node) { n.build = old })
	p.must("first", shape{Image: "a"})
	kept := p.volumeFile()
	if got := p.deploy("limits", shape{Image: "a", Limits: true}, 40*time.Second); got == "limits Succeeded" {
		t.Fatal("the older build finishes the deploy, so this run shows nothing")
	}
	apps, _ := p.c.Policy.Apps(p.c.State())
	if code, err := p.c.Try(0, "down", "down-app", apps.Records()[0].Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down"}); err != nil || code != state.Applied {
		t.Fatal("down", code, err)
	}
	retired := func() bool {
		apps, _ := p.c.Policy.Apps(p.c.State())
		r := apps.Records()
		return len(r) == 1 && r[0].Retirement != nil && r[0].Retirement.Status == "Retired"
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
		if retired() {
			t.Fatal("the older build finishes app down, so this run shows nothing")
		}
	}
	for i := len(p.c.Nodes) - 1; i > 0; i-- { // node 0 runs in this process
		p.c.Nodes[i].build = ""
		if err := p.c.RestartDaemon(i); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
	}
	p.c.Wait("the app retired", retired)
	for i, n := range p.c.Nodes {
		if left := n.Engine.Containers(nil); len(left) != 0 {
			t.Error("containers left after down on node ", i, left)
		}
	}
	kept("the down")
	p.must("again", shape{Image: "a", Limits: true})
	kept("the next deploy")
}
