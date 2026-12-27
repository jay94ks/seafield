// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A deploy with every result that has not completed is replaced by a deploy of
// a changed file, and only of a changed file.
func TestAppScenarioTakeoverOfAWaitingDeploy(t *testing.T) {
	f, app := beginImageReplacement(t, true)
	x := newAppScenario(t, f, app)
	x.run()
	x.features = []buildinfo.Feature{buildinfo.AppVerifyingTakeoverV1}
	x.edit("waits", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.CPUs, web.Memory = "0.2", "50331648"
		c.Services["web"] = web
	})
	for x.applyAllowed() {
	}
	_, i, e := x.view()
	if e.Status() != "Verifying" {
		t.Fatal("fixture: the deploy does not wait", e.Status())
	}
	x.edit("fixed", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.CPUs = "0.3"
		c.Services["web"] = web
	})
	_, after, e := x.view()
	if e.ActiveOperation() != "fixed" || after.Revision() == i.Revision() {
		t.Fatal("not taken over", e.ActiveOperation(), e.Status())
	}
	x.run()
	x.replay()
}
