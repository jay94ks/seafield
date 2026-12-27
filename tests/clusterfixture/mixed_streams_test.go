// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestSharedStreamsWithAnOlderBuild runs the gateway and the task nodes on
// different builds, in both directions, then brings the old side up one node
// at a time. Requests and an event stream go through the gateway throughout,
// and no request fails outside a restart.
//
// SFC_OLD_BUILD is this package's test binary built from the older version
// (go test -c).
func TestSharedStreamsWithAnOlderBuild(t *testing.T) {
	old := os.Getenv("SFC_OLD_BUILD")
	if old == "" || os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_OLD_BUILD and SFC_DEPLOY_FAULTS to run against an older build")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for name, older := range map[string][]int{"old task nodes": {1, 2}, "old gateway": {3}} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			p := newProd(t, ctx, func(n *Node) {
				for _, i := range older {
					if n.ID == prodIDs[i] {
						n.build = old
					}
				}
			})
			if got := p.deploy("first", shape{Image: "a"}, deployLimit); got != "first Succeeded" {
				p.report()
				t.Fatal(got)
			}
			p.answersAll("first")
			check := func(when string) {
				p.mu.Lock()
				p.step = when
				p.mu.Unlock()
				stop := p.watch()
				p.events(when)
				time.Sleep(5 * time.Second)
				stop()
				for k, v := range p.bad {
					t.Errorf("%d x %s", v, k)
				}
				clear(p.bad)
			}
			check("mixed")
			for _, i := range older {
				p.c.Nodes[i].build = ""
				if err := p.c.RestartDaemon(i); err != nil {
					t.Fatal(err)
				}
				p.answersAll("after the restart")
				time.Sleep(10 * time.Second)
				check("after " + p.c.Nodes[i].ID + " was updated")
			}
		})
	}
}

// events reads some events of each host's event stream through the gateway.
func (p *prod) events(when string) {
	for _, host := range prodHosts {
		ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(p.host, "80")+"/events", nil)
		if err != nil {
			p.t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			p.t.Errorf("%s: %s events: %v", when, host, err)
			cancel()
			continue
		}
		lines := bufio.NewScanner(res.Body)
		got := 0
		for got < 10 && lines.Scan() {
			if lines.Text() != "" {
				got++
			}
		}
		if res.StatusCode != 200 || got < 10 {
			p.t.Errorf("%s: %s events: status %d, %d events, %v", when, host, res.StatusCode, got, lines.Err())
		}
		_ = res.Body.Close()
		cancel()
	}
}
