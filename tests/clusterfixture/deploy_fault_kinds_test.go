// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestDeployKinds redeploys the same file, only env values, only one service
// and one route less and more, and requires each to end with the staying
// services answering 200.
func TestDeployKinds(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	running := func() (out []string) {
		for _, n := range p.c.Nodes {
			out = append(out, n.Engine.Running()...)
		}
		slices.Sort(out)
		return out
	}
	step := func(id string, s shape) {
		t.Helper()
		started := time.Now()
		if got := p.deploy(id, s, deployLimit); got != id+" Succeeded" {
			p.report()
			t.Fatal(id, ": ", got)
		}
		t.Logf("TIME %s %s", id, time.Since(started).Round(100*time.Millisecond))
	}
	step("first", shape{Image: "a"})
	p.answersAll("first")
	stop := p.watch()
	before := running()
	step("same", shape{Image: "a"})
	if after := running(); !slices.Equal(before, after) {
		t.Errorf("the same file replaced containers: %v then %v", before, after)
	}
	step("env", shape{Image: "a", Env: "two"})
	step("shell-only", shape{Image: "a", Env: "two", ShellImage: "b"})
	step("unrouted", shape{Image: "a", Env: "two", ShellImage: "b", Unrouted: true})
	step("routed", shape{Image: "a", Env: "two", ShellImage: "b"})
	p.answersAll("routed")
	step("plain", shape{Image: "a"})
	stop()
	for k, v := range p.bad {
		// ws.example is not routed between these two deploys.
		if strings.Contains(k, prodHosts[2]) && (strings.Contains(k, "during unrouted") || strings.Contains(k, "during routed")) {
			continue
		}
		t.Errorf("an answer other than 200 while the service stays: %d x %s", v, k)
	}
}
