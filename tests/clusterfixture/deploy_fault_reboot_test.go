// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
)

// TestRebootDuringASurgeWithSecrets empties the input memory of a task server
// (a daemon start of the harness is a boot for it) while a deploy waits for a
// new container, before the new gateway there is healthy and after it, and
// requires the next deploy to succeed and every address to answer.
func TestRebootDuringASurgeWithSecrets(t *testing.T) {
	for name, stuck := range map[string]string{"before": "rt-gateway", "after": "server"} {
		t.Run(name, func(t *testing.T) {
			p, version := secretProd(t)
			held := version
			held.Image, held.Stuck = "b", stuck
			if got := p.deploy("stuck", held, 90*time.Second); got != "stuck Applying" {
				p.report()
				t.Fatal(got)
			}
			if err := p.c.StopDaemon(2); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Second)
			if err := p.c.StartDaemon(2); err != nil {
				t.Fatal(err)
			}
			version.Image = "d"
			if got := p.deploy("fix", version, deployLimit); got != "fix Succeeded" {
				p.report()
				t.Fatal(got)
			}
			p.answersAll("fix")
		})
	}
}

// TestRebootBeforeTheDeployReachesAServer boots a task server again while a
// deploy still waits for its first wave elsewhere: the containers there that
// the deploy has not changed start again with their secrets.
func TestRebootBeforeTheDeployReachesAServer(t *testing.T) {
	p, version := secretProd(t)
	held := version
	held.Image, held.Stuck = "b", "server"
	if got := p.deploy("stuck", held, 90*time.Second); got != "stuck Applying" {
		p.report()
		t.Fatal(got)
	}
	p.boot(2)
	for deadline := time.Now().Add(4 * time.Minute); !p.running("shell") || !p.running("scheduler"); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			p.report()
			t.Fatal("not running again after the boot")
		}
	}
	version.Image = "d"
	if got := p.deploy("fix", version, deployLimit); got != "fix Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("fix")
}

// boot stops the engine of server i with its containers, and starts the
// machine and sfcd again.
func (p *prod) boot(i int) {
	t := p.t
	t.Helper()
	node := p.c.Nodes[i]
	var list []string
	for _, id := range node.Engine.Running() {
		if err := node.Engine.Exit(id, 0); err != nil {
			t.Fatal(err)
		}
		list = append(list, id)
	}
	if err := engine.WriteStoppedList(node.Config.Node.StateDir, list); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(node.Config.Node.StateDir, "simulated-boot"), []byte("second-boot"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.c.RestartDaemon(i); err != nil {
		t.Fatal(err)
	}
}
