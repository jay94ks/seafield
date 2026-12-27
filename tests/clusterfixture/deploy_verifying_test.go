// SPDX-License-Identifier: Apache-2.0
//go:build linux

package clusterfixture

import (
	"strings"
	"testing"
	"time"
)

// A deploy whose new line never passes its check waits for health for ever. A
// deploy of a corrected file replaces it: no app down, and every address that
// answered keeps answering.
func TestCorrectedFileReplacesAWaitingDeploy(t *testing.T) {
	for _, c := range []struct {
		name string
		fix  shape
		// restart has the server of the new service restart its sfcd
		// before the corrected file is deployed.
		restart bool
		// refused is how a deploy of fix is turned down.
		refused string
	}{
		{name: "line removed", fix: shape{Image: "a", Extra: true}},
		{name: "service and line removed", fix: shape{Image: "a"}},
		{name: "health corrected", fix: shape{Image: "a", Extra: true, Refused: true, RefusedHealth: "/readyz"}, refused: "code=51"},
		{name: "after a restart", fix: shape{Image: "a", Extra: true}, restart: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			step("first", shape{Image: "a"})
			stop := p.watch()
			if got := p.deploy("refused", shape{Image: "a", Extra: true, Refused: true}, time.Minute); got != "refused Verifying" {
				p.report()
				t.Fatal("the deploy does not wait: ", got)
			}
			if c.restart {
				if err := p.c.RestartDaemon(2); err != nil {
					t.Fatal(err)
				}
			}
			if c.refused != "" {
				// The health path is changed by taking the line out first.
				if got := p.deploy("turned-down", c.fix, time.Minute); !strings.Contains(got, c.refused) {
					t.Fatal("the change of health: ", got)
				}
				step("out", shape{Image: "a", Extra: true})
			}
			step("fixed", c.fix)
			// The fixture's user ledger has room for no more deploys after
			// the two more of the refused case.
			if c.refused == "" {
				step("next", shape{Image: "b", Extra: c.fix.Extra, Refused: c.fix.Refused, RefusedHealth: c.fix.RefusedHealth})
			}
			stop()
			p.keptAnswering()
		})
	}
}

// A one-shot container that ends with an error holds back what depends on it,
// and a first deploy has nothing to replace. A deploy of a corrected file
// replaces it: no app down, and the containers that did not change keep
// running.
func TestCorrectedFileReplacesADeployHeldByADependency(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	broken := shape{Image: "a", Crashes: "migrate"}
	if got := p.deploy("held", broken, time.Minute); got != "held Applying" {
		p.report()
		t.Fatal("the deploy does not wait: ", got)
	}
	if got := p.deploy("same", broken, time.Minute); !strings.Contains(got, "code=51") {
		t.Fatal("the same file: ", got)
	}
	before := p.containers(prodHosts[2])
	step("fixed", shape{Image: "a"})
	if after := p.containers(prodHosts[2]); !strings.Contains(before, "running=true") || before != after {
		t.Fatal("the unchanged containers: ", before, after)
	}
}

// A server that waits for another to be healthy has a line too: the wave that
// replaces the crashed one waits for the listener, so the waiting server is
// started in it. A corrected file that crashes again can be replaced by a
// third.
func TestCorrectedFileReplacesADeployHeldByAHealthyDependency(t *testing.T) {
	for _, c := range []struct {
		name     string
		together bool
		again    bool
	}{
		{name: "server on another node"},
		{name: "server on the same node", together: true},
		{name: "the corrected file crashes too", again: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			broken := shape{Image: "a", Crashes: "shell", Healthy: true, Together: c.together}
			if got := p.deploy("held", broken, time.Minute); got != "held Applying" {
				p.report()
				t.Fatal("the deploy does not wait: ", got)
			}
			if c.again {
				broken.ShellImage = "b"
				if got := p.deploy("again", broken, time.Minute); got != "again Applying" {
					p.report()
					t.Fatal("the second file does not wait: ", got)
				}
			}
			step("fixed", shape{Image: "a", Healthy: true, Together: c.together})
		})
	}
}

// The waiting server also waits for a service the corrected file changes too:
// that one is replaced before the crashed one surges, and the deploy ends.
func TestCorrectedFileReplacesADeployWaitingForAnotherChange(t *testing.T) {
	for _, c := range []struct {
		name        string
		broken, fix shape
	}{
		{"volume on the crashed server's node", shape{Stored: true, VolumeOn: 2}, shape{Stored: true, VolumeOn: 2}},
		{"volume on another node", shape{Stored: true, VolumeOn: 1}, shape{Stored: true, VolumeOn: 1}},
		{"server on a server that replaces nothing", shape{Apart: true, Extra: true}, shape{Apart: true, Extra: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, step := serversProd(t, 15*time.Minute)
			broken, fix := c.broken, c.fix
			broken.Image, broken.Crashes, broken.Healthy = "a", "shell", true
			fix.Image, fix.SchedulerImage, fix.Healthy = "a", "b", true
			if got := p.deploy("held", broken, time.Minute); got != "held Applying" {
				p.report()
				t.Fatal("the deploy does not wait: ", got)
			}
			step("fixed", fix)
		})
	}
}

// A corrected file with a new image for every service, over a deploy whose
// crashed service is on a later server than another service of its listener:
// both are replaced beside their originals.
func TestCorrectedFileWithNewImagesForEveryServiceFinishes(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	got := p.deploy("held", shape{Image: "a", Crashes: "shell", Independent: true}, time.Minute)
	if got == "held Succeeded" {
		p.report()
		t.Fatal("the deploy does not wait: ", got)
	}
	t.Log("== ", got)
	step("fixed", shape{Image: "b", Independent: true})
}

// Both replicas of one service crashed, on two servers: the first wave gives
// the service a healthy backend, so the listener is up for the next.
func TestCorrectedFileReplacesDeadReplicasOnTwoServers(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	got := p.deploy("held", shape{Image: "a", Crashes: "rt-gateway", Independent: true}, time.Minute)
	if got == "held Succeeded" {
		p.report()
		t.Fatal("the deploy does not wait: ", got)
	}
	step("fixed", shape{Image: "b", Independent: true})
}

// Two dead services of one listener on two servers have no order: the deploy
// is refused, and the same file replaces everything at once.
func TestCorrectedFileWithTwoDeadServicesNeedsReplaceAll(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	got := p.deploy("held", shape{Image: "a", Crashes: "shell,server", Independent: true}, time.Minute)
	if got == "held Succeeded" {
		p.report()
		t.Fatal("the deploy does not wait: ", got)
	}
	p.refuseAfter = 2
	if got := p.deploy("refused", shape{Image: "b", Independent: true}, time.Minute); !strings.Contains(got, "code=51") {
		p.report()
		t.Fatal("two dead services on two servers: ", got)
	}
	p.refuseAfter = 0
	step("fixed", shape{Image: "b", Independent: true, ReplaceAll: true})
}

// The dead service waits for one on another server, and both get a new image:
// the deploy ends, or is turned down and the same file replaces everything.
func TestCorrectedFileForADeadServiceThatNeedsAnother(t *testing.T) {
	p, step := serversProd(t, 15*time.Minute)
	broken := shape{Image: "a", Crashes: "shell", ShellNeedsServer: true, Independent: true}
	if got := p.deploy("held", broken, time.Minute); got == "held Succeeded" {
		p.report()
		t.Fatal("the deploy does not wait: ", got)
	}
	fixed := shape{Image: "b", ShellNeedsServer: true, Independent: true}
	p.refuseAfter = 2
	got := p.deploy("fixed", fixed, 4*time.Minute)
	if got == "fixed Succeeded" {
		return
	}
	if !strings.Contains(got, "code=51") {
		p.report()
		t.Fatal("neither finished nor turned down: ", got)
	}
	p.refuseAfter = 0
	fixed.ReplaceAll = true
	step("replace-all", fixed)
}
