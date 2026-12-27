// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/tests/enginefake"
)

// While container stops hang, the network's DNS view of the change is still
// published and queries answer throughout.
func TestDNSViewIsPublishedWhileAContainerStopHangs(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	if got := p.deploy("first", shape{Image: "b"}, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	// read gives the number of names in the published view that node i
	// serves, and whether the view equals the one derived now.
	read := func(i int) (names int, current bool) {
		s := p.c.State()
		apps, err := p.c.Policy.ReadApps(s)
		if err != nil {
			t.Fatal(err)
		}
		_, rows, _ := apps.NetworkDNS(p.c.Nodes[i].Key)
		if len(rows) == 0 {
			t.Fatal("no DNS rows on node", i)
		}
		for _, row := range rows {
			if _, _, err := p.c.Policy.AppDNSServingMaterial(s, p.c.Nodes[i].Key, row.Config.Tenant, row.Config.ID); err != nil {
				t.Fatal("a query is refused on node", i, err)
			}
			_, _, err := p.c.Policy.AppDNSMaterial(s, p.c.Nodes[i].Key, row.Config.Tenant, row.Config.ID)
			current = err == nil
			names += len(row.Config.Names)
		}
		return names, current
	}
	var before [3]int
	for _, i := range []int{1, 2} {
		deadline := time.Now().Add(time.Minute)
		for n, current := read(i); ; n, current = read(i) {
			if current && n > 0 {
				before[i] = n
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no published view before the change")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	release := make(chan struct{})
	var once sync.Once
	held := make(chan struct{})
	for _, i := range []int{1, 2} {
		p.c.Nodes[i].Engine.SetFault(func(_, path string) enginefake.Fault {
			if strings.HasSuffix(path, "/stop") {
				once.Do(func() { close(held) })
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return enginefake.NoFault
		})
	}
	t.Cleanup(func() { close(release) })
	apps, _ := p.c.Policy.Apps(p.c.State())
	if code, err := p.c.Try(0, "down", "down-app", apps.Records()[0].Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down"}); err != nil || code != state.Applied {
		t.Fatal("down", code, err)
	}
	select {
	case <-held:
	case <-time.After(2 * time.Minute):
		t.Fatal("no container stop was asked")
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		n1, current1 := read(1)
		n2, current2 := read(2)
		if current1 && current2 && n1 < before[1] && n2 < before[2] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the view was not published while a stop hangs", n1, before[1], current1, n2, before[2], current2)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
