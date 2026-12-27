// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestDeployNodeAway stops the daemon of a task node (2) just after a deploy
// begins, starts it again after away, and requires the deploy and the next one
// to succeed.
func TestDeployNodeAway(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for name, away := range map[string]time.Duration{"30s": 30 * time.Second, "3m": 3 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			p := newProd(t, ctx)
			if got := p.deploy("first", shape{Image: "a"}, deployLimit); got != "first Succeeded" {
				p.report()
				t.Fatal(got)
			}
			p.answersAll("first")
			stop := p.watch()
			began, stopped, back := time.Now(), false, false
			p.tick = func() {
				switch {
				case !stopped:
					stopped = true
					// my.example has one replica, on the server that is away.
					p.mu.Lock()
					p.outages = map[string]*outage{prodHosts[1]: {from: time.Now()}}
					p.mu.Unlock()
					if err := p.c.StopDaemon(2); err != nil {
						t.Fatal(err)
					}
					began = time.Now()
				case !back && time.Since(began) > away:
					back = true
					p.report()
					p.startAway(t)
				}
			}
			got := p.deploy("images", shape{Image: "b"}, away+4*time.Minute)
			t.Log(got, "after", time.Since(began).Round(time.Second), "node started again:", back)
			p.tick = nil
			if !back {
				p.startAway(t)
			}
			if got != "images Succeeded" {
				p.report()
				t.Fatal(got)
			}
			if got := p.deploy("next", shape{Image: "a"}, deployLimit); got != "next Succeeded" {
				p.report()
				t.Fatal(got)
			}
			stop()
			for k, v := range p.bad {
				t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
			}
		})
	}
}

// startAway starts the stopped server again.
func (p *prod) startAway(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	p.outages[prodHosts[1]].started = time.Now()
	p.mu.Unlock()
	if err := p.c.StartDaemon(2); err != nil {
		t.Fatal(err)
	}
}
