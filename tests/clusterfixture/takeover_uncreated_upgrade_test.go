// SPDX-License-Identifier: Apache-2.0

//go:build linux

package clusterfixture

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// An app whose takeover of a never-created container waits on an older build
// gets out once its servers are restarted on this one: the waiting deploy
// finishes by itself, or `app down` ends it.
//
// SFC_OLD_BUILD is this package's test binary built from the older version
// (go test -c).
func TestRestartFreesAWaitingTakeoverOfANeverCreatedContainer(t *testing.T) {
	old := os.Getenv("SFC_OLD_BUILD")
	if old == "" {
		t.Skip("set SFC_OLD_BUILD to run against an older build")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for name, down := range map[string]bool{"the deploy finishes": false, "app down": true} {
		t.Run(name, func(t *testing.T) { restartFrees(t, old, down) })
	}
}

func restartFrees(t *testing.T, old string, down bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx, func(n *Node) { n.build = old })
	for _, n := range p.c.Nodes {
		n.Engine.RefuseCreate(func(env []string) bool { return slices.Contains(env, "STUCK=1") })
	}
	p.must("first", shape{Image: "a"})
	if got := p.deploy("broken", shape{Image: "b", Stuck: "server"}, 40*time.Second); got == "broken Succeeded" {
		t.Fatal("the deploy does not wait: ", got)
	}
	if got := p.deploy("fixed", shape{Image: "c"}, 90*time.Second); got == "fixed Succeeded" {
		t.Fatal("the older build finishes the deploy, so this run shows nothing")
	}
	// downApp asks once and returns the code.
	tries := 0
	downApp := func() (state.Code, error) {
		tries++
		apps, err := p.c.Policy.Apps(p.c.State())
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("down%d", tries)
		return p.c.Try(0, id, "down-app", apps.Records()[0].Revision, control.AppDown{Tenant: "shop", App: "web", Operation: id})
	}
	retired := func() bool {
		apps, _ := p.c.Policy.Apps(p.c.State())
		r := apps.Records()
		return len(r) == 1 && r[0].Retirement != nil && r[0].Retirement.Status == "Retired"
	}
	accepted := false
	if down {
		// The older build may take the down, but it never gets to its end.
		code, err := downApp()
		accepted = err == nil && code == state.Applied
		t.Log("down on the older build: ", code, err)
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
			if retired() {
				t.Fatal("the older build finishes app down, so this run shows nothing")
			}
		}
	}
	for i := len(p.c.Nodes) - 1; i > 0; i-- { // node 0 runs in this process
		p.c.Nodes[i].build = ""
		if err := p.c.RestartDaemon(i); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
	}
	if down {
		for end := time.Now().Add(2 * time.Minute); !accepted; time.Sleep(time.Second) {
			code, err := downApp()
			accepted = err == nil && code == state.Applied
			if !accepted && time.Now().After(end) {
				p.report()
				t.Fatal("app down is still refused: ", code, err)
			}
		}
		c := p.c
		c.Wait("the app retired", retired)
		for i, n := range c.Nodes {
			if left := n.Engine.Containers(nil); len(left) != 0 {
				t.Error("containers left after down on node ", i, left)
			}
		}
		return
	}
	if got := p.settle("fixed", deployLimit); got != "fixed Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.must("next", shape{Image: "a"})
}
