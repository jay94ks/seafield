// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The permit a server asks before it publishes inputs is refused for the
// generation a takeover discarded, so nothing publishes it after it was closed.
func TestAppBindingPermitRefusesADiscardedGeneration(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1, buildinfo.AppTakeoverAddressesV1}
	x.applyAllowed()
	apps, _, e := x.view()
	var before []deployment.ObjectRef
	for _, step := range e.Steps() {
		if stage, _ := e.Stage(step.Key); step.Kind == "task" && stage.Result != nil {
			before = append(before, deployment.ObjectRef{Key: step.Key, Generation: stage.Result.Generation, Revision: stage.Result.Revision})
		}
	}
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	x.applyAllowed()
	apps, _, e = x.view()
	open := e.AbandonedOpen()
	if len(open) == 0 {
		t.Fatal("not taken over", before)
	}
	stage, _ := e.Stage(open[0])
	ref := deployment.ObjectRef{Key: open[0], Generation: stage.Abandoned.Result.Generation, Revision: stage.Abandoned.Result.Revision}
	b, ok := apps.Binding(ref)
	if !ok {
		t.Fatal("the discarded generation has no binding")
	}
	if _, err := f.p.AppBindingPermit(f.s, [32]byte(x.key().Public().(ed25519.PublicKey)), AppBindingRequest{Task: ref, Digest: b.Digest(), At: 10}); err == nil {
		t.Fatal("the discarded generation is still permitted")
	}
}
