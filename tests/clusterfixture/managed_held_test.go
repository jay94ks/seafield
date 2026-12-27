// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jay94ks/seafield/tests/enginefake"
)

// TestManagedPassHeld holds every engine call of the task nodes for longer
// than the grant table is trusted, and requires the gateway to keep being let
// in to their backends.
func TestManagedPassHeld(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	if got := p.deploy("first", shape{Image: "a"}, deployLimit); got != "first Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("first")
	stop := p.watch()
	release := make(chan struct{})
	for _, i := range []int{1, 2} {
		p.c.Nodes[i].Engine.SetFault(func(_, path string) enginefake.Fault {
			if path != "/events" {
				<-release
			}
			return enginefake.NoFault
		})
	}
	time.Sleep(75 * time.Second)
	close(release)
	time.Sleep(10 * time.Second)
	stop()
	for k, v := range p.bad {
		t.Errorf("an answer other than 200 while the engine is slow: %d x %s", v, k)
	}
}
