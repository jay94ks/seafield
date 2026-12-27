// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"testing"
	"time"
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
