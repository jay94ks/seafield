// SPDX-License-Identifier: Apache-2.0

package app

import (
	"maps"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/observability"
)

// A pull's numbers move all the time. A report shows a new value at most
// once in this long, and a change of the numbers alone wakes nothing.
const pullProgressEvery = 10 * time.Second

type pullShown struct {
	latest, shown observability.PullProgress
	at            time.Time
}

func (p *pullShown) set(v engine.PullProgress) {
	p.latest = observability.PullProgress{Bytes: v.Bytes, Total: v.Total, TotalKnown: v.TotalKnown, Done: v.Done, Layers: v.Layers, Unpacking: v.Unpacking, At: uint64(v.At.UnixMilli())}
}

func (p *pullShown) read(now time.Time) observability.PullProgress {
	if p.shown == (observability.PullProgress{}) || now.Sub(p.at) >= pullProgressEvery {
		p.shown, p.at = p.latest, now
	}
	return p.shown
}

type stepPull struct {
	image    string
	progress pullShown
}

// reportsProgress: an older member refuses a report with a field it does not
// know, so the numbers are sent only while every member has the feature.
func (r *Runtime) reportsProgress() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberImageProgressV1)
}

// stepPullProgress follows the image a container is being made from.
func (r *Runtime) stepPullProgress(key, image string) (func(engine.PullProgress), func()) {
	w := &r.imageWaves
	pull := &stepPull{image: image}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pulls == nil {
		w.pulls = map[string]*stepPull{}
	}
	w.pulls[key] = pull
	return func(v engine.PullProgress) {
			w.mu.Lock()
			defer w.mu.Unlock()
			pull.progress.set(v)
		}, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.pulls[key] == pull {
				delete(w.pulls, key)
			}
		}
}

// pulling says whether an image is being got now.
func (w *imageWaves) pulling() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, job := range w.jobs {
		if job.answer.State == observability.FetchPulling {
			return true
		}
	}
	return len(w.pulls) > 0
}

// stepPulls are the pulls that moved, for the node report.
func (w *imageWaves) stepPulls(now time.Time) []observability.ImagePull {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []observability.ImagePull
	for _, key := range slices.Sorted(maps.Keys(w.pulls)) {
		pull := w.pulls[key]
		if progress := pull.progress.read(now); progress != (observability.PullProgress{}) && len(out) < observability.MaxImagePulls {
			out = append(out, observability.ImagePull{Key: key, Image: pull.image, Progress: progress})
		}
	}
	return out
}
