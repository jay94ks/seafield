// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/jay94ks/seafield/tests/enginefake"
)

// A running fetch takes what a later pass wants: a reference that could not
// be named at first does not stay failed.
func TestImageFetchTakesTheLatestList(t *testing.T) {
	fake, err := enginefake.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	ref := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	fake.Publish(cfg, ref)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	docker, err := engine.Open(ctx, fake.Endpoint(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{ctx: ctx, docker: docker}
	job := &imageWave{cancel: cancel, images: []wantedImage{{ref: ref, failed: "IMAGE_INVALID"}}, changed: make(chan struct{}, 1)}
	r.imageWaves.add("wave", job)
	go r.fetchImages(ctx, "wave", job)
	state := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if got := r.imageWaves.reports(false)[0]; got.State == want {
				return
			} else if time.Now().After(deadline) {
				t.Fatal(want, got)
			}
		}
	}
	state(observability.FetchError)
	// Unchecked with no copy and nothing to pull it with, then present.
	if !r.imageWaves.update("wave", []wantedImage{{ref: ref, unchecked: true}}) {
		t.Fatal("no job")
	}
	state(observability.FetchUnchecked)
}

// A report that changes a server's image answers runs the managed step; the
// same answers sent again do not.
func TestChangedImageAnswersWakeTheManagedStep(t *testing.T) {
	r := &Runtime{waits: wait.NewHub()}
	report := func(state string) observability.Report {
		return observability.Report{Host: &observability.Host{Fetches: []observability.ImageFetch{{Tenant: "shop", App: "web", State: state}}}}
	}
	pulling, ready := report(observability.FetchPulling), report(observability.FetchReady)
	woke := func(prior *observability.Report, next observability.Report) bool {
		sub := r.waits.Watch("test", wait.On(wait.Wake, wakeImageAnswers))
		defer sub.Close()
		r.noteImageAnswers(prior, next)
		return len(sub.Reasons()) != 0
	}
	if !woke(nil, pulling) || !woke(&pulling, ready) {
		t.Fatal("a changed answer did not wake")
	}
	if woke(&ready, ready) || woke(nil, observability.Report{}) {
		t.Fatal("an unchanged report woke")
	}
}
