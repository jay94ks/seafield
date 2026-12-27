// SPDX-License-Identifier: Apache-2.0
//go:build linux

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A server added to a service's nodes: has its replica put behind the running
// ingress: the deploy ends, no address stops answering, and the next deploy
// works. Set SFC_DEPLOY_FAULTS to run it (it takes minutes).

func serversProd(t *testing.T, limit time.Duration) (*prod, func(id string, s shape)) {
	t.Helper()
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	t.Cleanup(cancel)
	p := newProdServers(t, ctx, true)
	return p, func(id string, s shape) {
		t.Helper()
		started := time.Now()
		if got := p.deploy(id, s, 4*time.Minute); got != id+" Succeeded" {
			p.report()
			t.Fatal("did not end: ", got)
		}
		t.Logf("%s ended in %s", id, time.Since(started).Round(100*time.Millisecond))
		p.answersAll(id)
	}
}

// keptAnswering fails on any answer that was not 200 while watched.
func (p *prod) keptAnswering() {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range p.bad {
		p.t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
	p.bad = map[string]int{}
}

func TestServersAddedWithImages(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	step("first", shape{Image: "a", GatewayOn: []int{1}})
	stop := p.watch()
	step("add", shape{Image: "b", GatewayOn: []int{1, 2}})
	step("add-third", shape{Image: "c", GatewayOn: []int{1, 2, 4}})
	step("next", shape{Image: "a", GatewayOn: []int{1, 2, 4}})
	stop()
	p.keptAnswering()
}

func TestServersAddedSameImages(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	step("first", shape{Image: "a", GatewayOn: []int{1}})
	stop := p.watch()
	step("add", shape{Image: "a", GatewayOn: []int{1, 2}})
	step("add-third", shape{Image: "a", GatewayOn: []int{1, 2, 4}})
	step("more-each", shape{Image: "a", GatewayOn: []int{1, 2, 4}, PerNode: 2})
	step("next", shape{Image: "b", GatewayOn: []int{1, 2, 4}, PerNode: 2})
	stop()
	p.keptAnswering()
}

// The added server's containers are unhealthy for the first half minute, with
// new images and without.
func TestServerAddedUnhealthy(t *testing.T) {
	for _, c := range []struct{ name, image string }{{"new images", "b"}, {"same images", "a"}} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			step("first", shape{Image: "a", GatewayOn: []int{1}})
			stop := p.watch()
			p.setSick(4)
			clear := time.AfterFunc(30*time.Second, func() { p.setSick(-1) })
			defer clear.Stop()
			step("add", shape{Image: c.image, GatewayOn: []int{1, 4}})
			p.setSick(-1)
			step("next", shape{Image: "c", GatewayOn: []int{1, 4}})
			stop()
			p.keptAnswering()
		})
	}
}

// The added server's sfcd stops as the deploy begins and returns half a
// minute later.
func TestServerAddedAway(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	step("first", shape{Image: "a", GatewayOn: []int{1}})
	stop := p.watch()
	if err := p.c.StopDaemon(4); err != nil {
		t.Fatal(err)
	}
	back := make(chan error, 1)
	time.AfterFunc(30*time.Second, func() { back <- p.c.StartDaemon(4) })
	step("add", shape{Image: "b", GatewayOn: []int{1, 4}})
	if err := <-back; err != nil {
		t.Fatal(err)
	}
	step("next", shape{Image: "c", GatewayOn: []int{1, 4}})
	stop()
	p.keptAnswering()
}

// setSick has the containers of server i answer 503; -1: none.
func (p *prod) setSick(i int) {
	p.mu.Lock()
	p.sick = i
	p.mu.Unlock()
}

// asksOnly sends requests to rt-gateway's address and fails when a replica
// outside keep answers one.
func (p *prod) asksOnly(when string, keep ...string) {
	p.t.Helper()
	p.mu.Lock()
	clear(p.hits)
	p.mu.Unlock()
	for range 40 {
		if code, body := p.get(prodHosts[2]); code != 200 {
			p.t.Errorf("%s: %s answers %d %s", when, prodHosts[2], code, body)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	answered := 0
	for replica, n := range p.hits {
		if !strings.HasPrefix(replica, "rt-gateway/") {
			continue
		}
		if !slices.Contains(keep, replica) {
			p.t.Errorf("%s: %s answered %d requests after it left", when, replica, n)
		}
		answered += n
	}
	if answered == 0 {
		p.t.Errorf("%s: no replica was asked", when)
	}
}

func replicaOn(server, r int) string {
	return "rt-gateway/" + append(slices.Clone(prodIDs), secondID)[server] + "/r" + strconv.Itoa(r)
}

// A server taken out of nodes: has its replica leave the running ingress, with
// new images and without. Its container stays, like one of a service that left
// the file.
func TestServerRemoved(t *testing.T) {
	for _, c := range []struct{ name, image string }{{"new images", "b"}, {"same images", "a"}} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			step("first", shape{Image: "a", GatewayOn: []int{1, 4}})
			stop := p.watch()
			step("remove", shape{Image: c.image, GatewayOn: []int{1}})
			p.asksOnly("remove", replicaOn(1, 1))
			step("next", shape{Image: "c", GatewayOn: []int{1}})
			p.asksOnly("next", replicaOn(1, 1))
			stop()
			p.keptAnswering()
		})
	}
}

// per_node 2 -> 1 has the second replica of each server leave the running
// ingress.
func TestReplicasPerNodeReduced(t *testing.T) {
	for _, c := range []struct{ name, image string }{{"new images", "b"}, {"same images", "a"}} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			step("first", shape{Image: "a", PerNode: 2})
			stop := p.watch()
			step("fewer", shape{Image: c.image})
			p.asksOnly("fewer", replicaOn(1, 1), replicaOn(2, 1))
			step("next", shape{Image: "c"})
			p.asksOnly("next", replicaOn(1, 1), replicaOn(2, 1))
			stop()
			p.keptAnswering()
		})
	}
}

// The Tasks of a service are all replaced by others when its placement changes
// between node: and nodes:, or to other servers: the old ones answer until a
// new one does.
func TestServiceMovedToOtherServers(t *testing.T) {
	for _, c := range []struct {
		name     string
		from, to []int
		image    string
		// down is a server whose sfcd is stopped while the file changes.
		down int
	}{
		{name: "node to nodes, same images", to: []int{1, 2}, image: "a"},
		{name: "node to nodes, new images", to: []int{1, 2}, image: "b"},
		{name: "nodes to node, same images", from: []int{1, 2}, image: "a"},
		{name: "one server to another", from: []int{1}, to: []int{2}, image: "a"},
		{name: "the kept replica is down", from: []int{1, 2}, to: []int{2, 4}, image: "a", down: 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			step("first", shape{Image: "a", ShellNodes: c.from})
			stop := p.watch()
			if c.down != 0 {
				if err := p.c.StopDaemon(c.down); err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(30*time.Second, func() {
					if err := p.c.StartDaemon(c.down); err != nil {
						t.Error(err)
					}
				})
			}
			step("move", shape{Image: c.image, ShellNodes: c.to})
			time.Sleep(5 * time.Second)
			step("next", shape{Image: "c", ShellNodes: c.to})
			stop()
			p.keptAnswering()
		})
	}
}

// A move whose new containers never answer leaves the old ones serving, also
// after sfcd restarts on their server and on the gateway.
func TestStuckMoveKeepsTheOldContainersAcrossRestarts(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	step("first", shape{Image: "a"})
	stop := p.watch()
	moved := shape{Image: "b", ShellNodes: []int{1, 2}, Stuck: "shell"}
	if got := p.deploy("stuck", moved, time.Minute); got == "stuck Succeeded" {
		t.Fatal("the deploy does not wait")
	}
	if err := p.c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Second)
	stop()
	p.keptAnswering()
	// Requests are refused while the gateway's sfcd is down.
	if err := p.c.RestartDaemon(3); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Second)
	stop = p.watch()
	time.Sleep(20 * time.Second)
	stop()
	p.keptAnswering()
}
