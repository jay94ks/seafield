// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
)

// The first deploy of an adopted app is made from the digest the old cluster
// ran: it resolves no tag for that service, and a later deploy without the
// record resolves it as usual.
func TestAdoptedImageIsUsedWithoutResolution(t *testing.T) {
	digest := "docker.io/library/php@sha256:" + strings.Repeat("d", 64)
	images := []AdoptedImage{{Task: "web", Ref: phpTag, Digest: digest}}
	if !images[0].Valid() || (AdoptedImage{Task: "web", Ref: phpTag, Digest: "docker.io/library/other@sha256:" + strings.Repeat("d", 64)}).Valid() {
		t.Fatal("validation")
	}
	for _, adopted := range []bool{true, false} {
		f := makeFixture(t)
		ctx := contextFor(t, f)
		if adopted {
			ctx.OldImages = map[string][]AdoptedImage{"php-mysql": images}
		}
		b, err := Compile(tagCompose(t), f.c, ctx)
		if err != nil {
			t.Fatal(err)
		}
		x := runFixture(t)
		x.f, x.b = f, b
		inv := inventoryFor(t, x, ctx)
		e := inv.e
		web := ResourceKey("task", "tenant", "php-mysql", "web")
		step := b.Steps()[slices.IndexFunc(b.Steps(), func(s Step) bool { return s.Key == web })]
		want, digests := "", []string(nil)
		if adopted {
			want, digests = digest, []string{digest}
		}
		if e.PinnedImage(web) != want || !slices.Equal(e.StepImageDigests(step), digests) || slices.Contains(e.TagImages(), phpTag) == adopted || e.imagesReady(e.index(web)) != adopted {
			t.Fatal(adopted, e.PinnedImage(web), e.StepImageDigests(step), e.TagImages())
		}
	}
}

// A Task's own entry goes before its service's, and another tag has none.
func TestAdoptedDigestPerTask(t *testing.T) {
	images := []AdoptedImage{{Task: "web", Ref: phpTag, Digest: "a"}, {Task: "web/" + srvA + "/r2", Ref: phpTag, Digest: "b"}}
	for task, want := range map[string]string{"web/" + srvA + "/r1": "a", "web/" + srvA + "/r2": "b", "web": "a", "db": ""} {
		if got := AdoptedDigest(images, task, phpTag); got != want {
			t.Fatal(task, got)
		}
	}
	if AdoptedDigest(images, "web", "docker.io/library/php:other") != "" {
		t.Fatal("another tag")
	}
}

// After the first deploy of an adopted app, the same document deploys again,
// now without the record: a tag that still means the same digest keeps every
// Task.
func TestSameDocumentAfterTheFirstDeployKeepsEveryTask(t *testing.T) {
	for _, replan := range []bool{true, false} {
		f := makeFixture(t)
		ctx := contextFor(t, f)
		ctx.OldImages = map[string][]AdoptedImage{"php-mysql": {{Task: "web", Ref: phpTag, Digest: phpRunning}}}
		b, err := Compile(tagCompose(t), f.c, ctx)
		if err != nil {
			t.Fatal(err)
		}
		shared, err := state.New("submitter")
		if err != nil {
			t.Fatal(err)
		}
		x := inventoryFor(t, &executionFixture{f, b, Execution{}, shared, 100}, ctx)
		if x.e.ImagesPending() {
			t.Fatal("a pinned tag is resolved", x.e.TagImages())
		}
		x.all()
		web := ResourceKey("task", "tenant", "php-mysql", "web")
		o := x.observation(web, true, false)
		o.TaskFact = &containerops.TaskFact{State: "running", ImageDigest: phpRunning}
		x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
		x.sync()
		x.redeploy(replan)
		next, err := x.resolve(phpRunning)
		if err != nil || next == nil {
			t.Fatal("planned again", replan, err)
		}
		x.e, x.b = *next, Blueprint{d: next.d.Plan}
		if _, replacing := x.e.Replacement(); replacing || len(x.e.TagMoves()) != 0 {
			t.Fatal("replaced", replan, x.e.TagMoves())
		}
		for _, step := range x.e.d.Plan.Steps {
			x.completeStep(step.Key)
			if stage, _ := x.e.Stage(step.Key); step.Kind == "task" && !stage.Noop {
				t.Fatal("the Task is made again", replan, step.Key, step.Pinned)
			}
		}
	}
}
