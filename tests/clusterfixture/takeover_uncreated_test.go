// SPDX-License-Identifier: Apache-2.0

//go:build linux

package clusterfixture

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// A container that can never be created is taken over, and what it held is
// closed: the app takes a further deploy.
func TestTakeoverOfAContainerThatIsNeverCreated(t *testing.T) {
	p := startProd(t)
	for _, n := range p.c.Nodes {
		n.Engine.RefuseCreate(func(env []string) bool { return slices.Contains(env, "STUCK=1") })
	}
	if got := p.deploy("broken", shape{Image: "b", Stuck: "server"}, 40*time.Second); got == "broken Succeeded" {
		t.Fatal("the deploy does not wait: ", got)
	}
	p.must("fixed", shape{Image: "c"})
	p.must("next", shape{Image: "a"})
}

// sfcd dies with a create on record: before the engine made the container, and
// after it made it but before sfcd heard. The next deploy still takes over.
func TestTakeoverAfterSfcdDiedCreatingAContainer(t *testing.T) {
	for name, after := range map[string]bool{"before the create": false, "before the answer": true} {
		t.Run(name, func(t *testing.T) {
			p := startProd(t)
			died := make(chan int, 1)
			var once sync.Once
			for i, n := range p.c.Nodes {
				if !after {
					n.Engine.RefuseCreate(func(env []string) bool { return slices.Contains(env, "STUCK=1") })
				}
				n.Engine.HoldCreate(func(env []string, created bool) (drop bool) {
					if created != after || !slices.Contains(env, "STUCK=1") {
						return false
					}
					once.Do(func() {
						if i == 0 {
							t.Error("the container is on node 0, which this process runs")
							return
						}
						if err := p.c.CrashDaemon(i); err != nil {
							t.Error(err)
							return
						}
						died <- i
						drop = !created
					})
					return drop
				})
			}
			broken := make(chan string, 1)
			go func() { broken <- p.deploy("broken", shape{Image: "b", Stuck: "server"}, 40*time.Second) }()
			select {
			case i := <-died:
				time.Sleep(3 * time.Second)
				if err := p.c.StartDaemon(i); err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Minute):
				t.Fatal("no create was reached")
			}
			if got := <-broken; got == "broken Succeeded" {
				t.Fatal("the deploy does not wait: ", got)
			}
			p.must("fixed", shape{Image: "c"})
			p.must("next", shape{Image: "a"})
		})
	}
}
