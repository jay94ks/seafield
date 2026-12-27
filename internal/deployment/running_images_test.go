// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"testing"
)

// The running image of a tag Task is the one its owner reported; while the
// newest container is not healthy and the original is held, the original's.
func TestRunningImages(t *testing.T) {
	x, key := tagFixture(t)
	want := RunningImage{Task: "web", Ref: phpTag, Digest: phpRunning}
	if got := x.a.RunningImages(); !slices.Contains(got, want) {
		t.Fatalf("%+v", got)
	}
	x.redeploy(true)
	if _, err := x.resolve(phpMoved); err != nil {
		t.Fatal(err)
	}
	if got := x.a.RunningImages(); !slices.Contains(got, want) {
		t.Fatalf("a deploy that has not replaced the container: %+v", got)
	}
	// The replacement was applied and reports its own image, never healthy.
	at, i := x.a.claim(key), x.a.d.Active
	original := x.a.d.Claims[at]
	o := *original.Observation
	fact := *o.TaskFact
	fact.ImageDigest = phpMoved
	o.TaskFact, o.Healthy = &fact, false
	x.a.d.Claims[at].Observation = &o
	stage := slices.IndexFunc(i.Stages, func(s StageRecord) bool { return s.Key == key })
	i.Stages[stage].Previous = &original
	if got := x.a.RunningImages(); !slices.Contains(got, want) {
		t.Fatalf("an unhealthy replacement beside its original: %+v", got)
	}
}

// A removed original is not what runs, and a claim without a digest takes the
// one its current stage observed for the same container.
func TestRunningImagesAfterTheOriginalIsGone(t *testing.T) {
	x, key := tagFixture(t)
	at, e := x.a.claim(key), x.a.d.Active
	stage := slices.IndexFunc(e.Stages, func(s StageRecord) bool { return s.Key == key })
	gone := x.a.d.Claims[at]
	o := *gone.Observation
	fact := *o.TaskFact
	fact.ImageDigest = phpMoved
	o.TaskFact, o.Healthy = &fact, false
	gone.Removed = true
	e.Stages[stage].Previous = &gone
	x.a.d.Claims[at].Observation = &o
	want := RunningImage{Task: "web", Ref: phpTag, Digest: phpMoved}
	if got := x.a.RunningImages(); !slices.Contains(got, want) {
		t.Fatalf("an unhealthy container after its original was removed: %+v", got)
	}
	e.Stages[stage].Previous = nil
	bare := *x.a.d.Claims[at].Observation
	bare.TaskFact = nil
	x.a.d.Claims[at].Observation = &bare
	reported := o
	reported.Native = x.a.d.Claims[at].Native
	e.Stages[stage].Observation = &reported
	if got := x.a.RunningImages(); !slices.Contains(got, want) {
		t.Fatalf("a claim without a digest: %+v", got)
	}
	reported.Native = "another"
	if got := x.a.RunningImages(); slices.Contains(got, want) {
		t.Fatalf("another container's observation: %+v", got)
	}
}
