// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/observability"
)

// The line of a wave that waits for an image says which of the cases it is,
// and only the answer for this operation, wave and image set counts.
func TestAppShowSaysWhereAWaitingImageStands(t *testing.T) {
	images := []deployment.FetchImage{{Task: "workload/task/shop/web/server", Node: "n1", Owner: [32]byte{1}, Image: "r.test/web@sha256:x"}}
	line := images[0].Task + " on n1" + deployment.WaitingImage + images[0].Image
	seen := &ImageSeen{}
	wait := &imageWaiting{operation: "op2", wave: 1, images: images, leader: "n0", seen: seen}
	report := func(at uint64, f ...observability.ImageFetch) observability.Report {
		return observability.Report{Node: "n1", Key: [32]byte{1}, At: at, Host: &observability.Host{Fetches: f}}
	}
	fetch := observability.ImageFetch{Tenant: "shop", App: "web", Operation: "op2", Wave: 1, Images: deployment.ImagesDigest(images, "n1"), State: observability.FetchPulling}
	with := func(change func(*observability.ImageFetch)) observability.ImageFetch {
		f := fetch
		change(&f)
		return f
	}
	const now = uint64(100 * 60_000)
	say := func(at uint64, reports ...observability.Report) string {
		return appWaitReasons([]string{line}, reports, at, "shop", "web", wait)[0][len(line):]
	}
	want := func(got, expected string) {
		t.Helper()
		if got != expected {
			t.Errorf("%q, want %q", got, expected)
		}
	}
	want(say(now, report(now, fetch)), " (it is getting it, for at least 0s)")
	want(say(now+90_000, report(now+89_000, fetch)), " (it is getting it, for at least 1m30s)")
	want(say(now, report(now, with(func(f *observability.ImageFetch) { f.State = observability.FetchReady }))), " (it has it; the leader (n0) has not taken the answer yet)")
	want(say(now, report(now, with(func(f *observability.ImageFetch) {
		f.State, f.Image, f.Code = observability.FetchError, "r.test/web", "IMAGE_PULL"
	}))), " (it cannot pull r.test/web: IMAGE_PULL)")
	want(say(now), " (no answer from it: no report from it at all)")
	// An answer of the deploy before, a report that does not count any more
	// and one signed by another server are no answers.
	want(say(now, report(now-2000, with(func(f *observability.ImageFetch) { f.Operation, f.State = "op1", observability.FetchError }))), " (no answer from it; its last report came 2s ago)")
	want(say(now, report(now-observability.MaxImageFetchAge-60_000, fetch)), " (no answer from it; its last report came 11m0s ago)")
	other := report(now, fetch)
	other.Key = [32]byte{2}
	want(say(now, other), " (no answer from it: no report from it at all)")
}
