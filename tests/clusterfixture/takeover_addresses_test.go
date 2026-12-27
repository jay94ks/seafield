// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
)

// startProd starts the app for one case.
func startProd(t *testing.T) *prod {
	t.Helper()
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	p.must("first", shape{Image: "a"})
	return p
}

func (p *prod) must(id string, s shape) {
	p.t.Helper()
	if got := p.deploy(id, s, 4*time.Minute); got != id+" Succeeded" {
		p.report()
		p.t.Fatal(id, ": ", got)
	}
	p.answersAll(id)
}

// stuck begins a version that cannot finish and leaves it waiting.
func (p *prod) stuck(id string, s shape) {
	p.t.Helper()
	got := p.deploy(id, s, 30*time.Second)
	if got == id+" Succeeded" {
		p.t.Fatal(id, " finished although a container never answers")
	}
	apps, _ := p.c.Policy.Apps(p.c.State())
	for _, r := range apps.Records() {
		raw, _ := json.Marshal(r.Replacement)
		p.t.Log(id, " waits in ", got, " ", string(raw))
	}
	for _, h := range prodHosts {
		code, body := p.get(h)
		p.t.Logf("WHILE %s: %s answers %d %.40s", id, h, code, body)
	}
}

// kept stops the watch and reports the answers that were not 200.
func (p *prod) kept(stop func()) {
	p.t.Helper()
	stop()
	for k, v := range p.bad {
		p.t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
}

// aside are the addresses a takeover keeps beside the two an endpoint holds
// for a surge.
func (p *prod) aside() []network.Generation {
	p.t.Helper()
	projection, err := p.c.Policy.ProjectResources(p.c.State())
	if err != nil {
		p.t.Fatal(err)
	}
	return projection.Addresses.Checkpoint().Left
}

// A deploy whose new containers never answer is taken over, with every
// endpoint of the app holding the original's and the stuck one's address,
// and every request is answered all along (app-takeover-addresses). No
// address stays aside: not after the takeover, a second one, or a down.
func TestTakeoverOfAStuckDeployWithAddresses(t *testing.T) {
	// One cluster goes through every case, the stuck service alternating,
	// to stay inside the package's time limit.
	const server, gateway = "server", "rt-gateway"
	p := startProd(t)
	p.stuck("stuck", shape{Image: "b", Stuck: gateway})
	// sfcd of the owner of a fenced address restarts before the release:
	// the release goes on from the stored state.
	restarted := p.restartBetweenFenceAndRelease()
	p.must("fixed", shape{Image: "b"})
	<-restarted
	p.c.Wait("no address is left aside", func() bool { return len(p.aside()) == 0 })
	// The restart takes a server's single replicas out, so the answers are
	// watched from here on: four takeovers in a row, then one that succeeds.
	stop := p.watch()
	p.stuck("again", shape{Image: "a", Stuck: server})
	p.stuck("twice", shape{Image: "c", Stuck: gateway})
	p.stuck("thrice", shape{Image: "a", Stuck: server})
	p.stuck("fourth", shape{Image: "c", Stuck: gateway})
	p.must("over", shape{Image: "c"})
	p.c.Wait("no address is left aside", func() bool { return len(p.aside()) == 0 })
	p.kept(stop)
	// Down right after the takeover.
	apps, _ := p.c.Policy.Apps(p.c.State())
	record := apps.Records()[0]
	p.c.Change(0, "down", "down-app", record.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: record.DownTarget})
	p.c.Wait("the app is down and no address is left aside", func() bool {
		for _, n := range p.c.Nodes {
			if len(n.Engine.Containers(nil)) != 0 {
				return false
			}
		}
		return len(p.aside()) == 0
	})
}

// restartBetweenFenceAndRelease restarts sfcd of the server that owns the
// first left-behind address once it is fenced and not yet released.
func (p *prod) restartBetweenFenceAndRelease() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			apps, err := p.c.Policy.Apps(p.c.State())
			if err != nil {
				continue
			}
			authority, _, known := apps.NetworkDNS(p.c.Nodes[0].Runtime.Identity.Public)
			if !known {
				continue
			}
			for _, alloc := range apps.OrphanAddresses(p.c.State(), "shop", "web") {
				if _, fenced := authority.AddressRetirement(alloc); !fenced {
					continue
				}
				for i, n := range p.c.Nodes {
					if n.child == nil {
						continue
					}
					if alloc.Owner != hex.EncodeToString(n.Key[:]) {
						continue
					}
					if err := p.c.RestartDaemon(i); err != nil {
						p.t.Error("restart", err)
					}
					p.t.Logf("== restarted %s with %s fenced", n.ID, alloc.Address)
					return
				}
			}
		}
		p.t.Log("== no fenced address of a joined server seen")
	}()
	return done
}
