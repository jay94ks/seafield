// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/tests/enginefake"
)

// The engine's API is away for some seconds and comes back while the
// containers run on, as when the engine restarts with live-restore: routed
// requests are all answered and no container is started again.
func TestEngineAwayKeepsServingWithoutNewStarts(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	if got := p.deploy("first", shape{Image: "b"}, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	p.answersAll("before")
	running := func(n *Node) []string {
		var out []string
		for _, id := range n.Engine.Running() {
			if strings.HasPrefix(n.Engine.Label(id, "org.sfc.key"), "workload/") {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return out
	}
	stop := p.watch()
	for _, i := range []int{1, 2} {
		n := p.c.Nodes[i]
		before := running(n)
		if len(before) == 0 {
			t.Fatal("no containers on node", i)
		}
		var away atomic.Bool
		var starts, failed atomic.Int32
		away.Store(true)
		n.Engine.SetFault(func(method, path string) enginefake.Fault {
			if method == "POST" && strings.HasSuffix(path, "/start") {
				starts.Add(1)
			}
			if away.Load() {
				failed.Add(1)
				return enginefake.FailBefore
			}
			return enginefake.NoFault
		})
		// An idle sfcd can go longer than this without asking its engine, so
		// the engine stays away until it was asked at least once.
		time.Sleep(8 * time.Second)
		for end := time.Now().Add(90 * time.Second); failed.Load() == 0 && time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond)
		}
		away.Store(false)
		// Long enough for sfcd to read the engine again and act on it.
		time.Sleep(30 * time.Second)
		if failed.Load() == 0 {
			t.Fatal("node", i, "did not ask its engine while it was away")
		}
		if after := running(n); !slices.Equal(before, after) || starts.Load() != 0 {
			t.Fatal("node", i, "containers", before, after, "starts", starts.Load())
		}
		n.Engine.SetFault(nil)
	}
	stop()
	for what, count := range p.bad {
		t.Error(count, what)
	}
	client, admin := p.c.AdminSession()
	page, err := client.AppPage(ctx, p.c.Peer(0), admin, "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range page.Items {
		if len(app.StartTries) != 0 {
			t.Error("start tries", app.StartTries)
		}
	}
}
