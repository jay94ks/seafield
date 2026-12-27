// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/wait"
)

// A wave that stops containers first waits until every server of it has the
// images of the wave (deployment phase "fetching"). Each server pulls them
// here, with the pull and the credentials a Task's preparation uses, and
// answers in its node report; nothing of it is stored.

const (
	imageRetryFirst = 5 * time.Second
	imageRetryMax   = 5 * time.Minute
	// codeImagePull is the code of a pull that failed without a finer one.
	codeImagePull = "PULL_FAILED"
)

// imageWaves are the waves this server is fetching images for, and the ones
// the leader has logged as passed without a check.
type imageWaves struct {
	mu     sync.Mutex
	jobs   map[string]*imageWave
	logged map[string]bool
	// pulls are the images got while containers are made, by Task key.
	pulls map[string]*stepPull
	// release ends the leader's reading of the other servers' reports.
	release func()
}

type imageWave struct {
	answer observability.ImageFetch
	cancel context.CancelFunc
	// images is what the latest pass wants; changed tells the fetch so.
	images  []wantedImage
	changed chan struct{}
	// progress is the pull that runs now.
	progress pullShown
}

// wantedImage is one image of a wave as this server has to get it.
type wantedImage struct {
	ref    string
	source deployment.ObjectRef
	digest [32]byte // of the source's binding
	// failed is why the reference cannot be named at all.
	failed string
	// unchecked says this server cannot pull it while the old container
	// runs: it has no original here, or the binding lacks the credentials.
	unchecked bool
}

// fetchWaveImages starts and stops this server's image fetches to match the
// waves that wait for them.
func (r *Runtime) fetchWaveImages(v cluster.View, apps control.Apps) {
	wanted := map[string]bool{}
	for _, app := range apps.Records() {
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok {
			continue
		}
		wave, images, ok := e.Pulling()
		if !ok {
			continue
		}
		mine := slices.DeleteFunc(slices.Clone(images), func(i deployment.FetchImage) bool { return i.Owner != r.Identity.Public })
		if len(mine) == 0 {
			continue
		}
		answer := observability.ImageFetch{Tenant: app.Tenant, App: app.App, Operation: e.ActiveOperation(), Wave: wave,
			Images: deployment.ImagesDigest(images, mine[0].Node), State: observability.FetchPulling}
		key := strings.Join([]string{app.Tenant, app.App, answer.Operation, strconv.Itoa(wave), answer.Images}, "\x00")
		wanted[key] = true
		// Named again each pass: resolutions and credentials can change.
		list := r.wantedImages(v, apps, app.Tenant, e, mine)
		if r.imageWaves.update(key, list) {
			continue
		}
		ctx, cancel := context.WithCancel(r.ctx)
		job := &imageWave{answer: answer, cancel: cancel, images: list, changed: make(chan struct{}, 1)}
		r.imageWaves.add(key, job)
		// The leader hears at once that the images are being got.
		if r.obsTopics != nil {
			r.obsTopics.measureNow()
		}
		go r.fetchImages(ctx, key, job)
	}
	r.imageWaves.keep(wanted)
}

func (r *Runtime) wantedImages(v cluster.View, apps control.Apps, tenant string, e deployment.Execution, images []deployment.FetchImage) []wantedImage {
	var out []wantedImage
	for _, image := range images {
		want := wantedImage{source: image.Source, unchecked: !image.Original}
		want.ref = image.Image
		if pinned, err := access.PinImage(image.Image); err == nil {
			want.ref = pinned.Reference
		} else if tag, ok := deployment.TagReference(image.Image); ok {
			local, _ := r.imageTags.Get(tenant, tag)
			if resolved, _, failure := e.TaskImageFor(image.Image, local); failure != "" {
				want.failed = failure
			} else if resolved.Source != "" {
				// A server's own copy stands for the tag: nothing to pull.
				continue
			} else {
				want.ref = resolved.Digest
			}
		}
		var sources []deployment.Source
		if image.Original {
			if b, ok := apps.Binding(image.Source); ok {
				want.digest = b.Digest()
				sources = b.Needs().RegistrySources
			}
		}
		if want.failed == "" && !want.unchecked {
			held, err := r.controlPolicy.PrefetchCredentials(v.State, tenant, want.ref, sources)
			want.unchecked = err == nil && !held
		}
		out = append(out, want)
	}
	return out
}

// fetchImages gets the images of one wave, trying a failed one again after a
// growing wait, until the wave no longer waits.
func (r *Runtime) fetchImages(ctx context.Context, key string, job *imageWave) {
	done := map[wantedImage]bool{}
	logged := ""
	wait := imageRetryFirst
	for {
		state, image, code := observability.FetchReady, "", ""
		var failure error
		for _, want := range r.imageWaves.wanted(job) {
			if done[want] {
				continue
			}
			present, err := r.fetchImage(ctx, want, func(v engine.PullProgress) {
				r.imageWaves.mu.Lock()
				defer r.imageWaves.mu.Unlock()
				job.progress.set(v)
			})
			// The next image starts from nothing.
			r.imageWaves.mu.Lock()
			job.progress = pullShown{}
			r.imageWaves.mu.Unlock()
			switch {
			case present:
				done[want] = true
			case want.unchecked:
				if state == observability.FetchReady {
					state, image = observability.FetchUnchecked, want.ref
				}
			case state != observability.FetchError:
				state, image, failure = observability.FetchError, want.ref, err
				if code = causeCode(err); code == "" {
					code = codeImagePull
				}
				if want.failed != "" {
					code = want.failed
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		r.answerImageWave(key, state, image, code)
		var retry <-chan time.Time
		if state == observability.FetchError {
			if now := image + " " + code; now != logged {
				logged = now
				logsub.Warnf(logsub.Engine, "app wave waits: the old containers keep running until this server has %s: %v (tried again with a growing wait)", image, failure)
			}
			retry = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-job.changed:
			wait = imageRetryFirst
		case <-retry:
			wait = min(2*wait, imageRetryMax)
		}
	}
}

// fetchImage reports whether the server has the image, pulling it when it may.
func (r *Runtime) fetchImage(ctx context.Context, want wantedImage, progress func(engine.PullProgress)) (bool, error) {
	if want.failed != "" {
		return false, deployment.ErrInputs
	}
	if r.docker == nil {
		return false, &nodeFailure{code: codeEngineUnavailable}
	}
	if _, err := r.docker.LocalImage(ctx, want.ref); err == nil {
		return true, nil
	}
	if want.unchecked {
		return false, nil
	}
	var auth engine.RegistryAuth
	if want.digest != ([32]byte{}) {
		var err error
		if auth, err = r.appRegistryImageAuth(ctx, want.source, want.digest, want.ref); err != nil {
			return false, err
		}
	}
	if _, err := r.docker.ImageWithAuth(ctx, want.ref, true, auth.WithProgress(progress)); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Runtime) answerImageWave(key, state, image, code string) {
	r.imageWaves.mu.Lock()
	job := r.imageWaves.jobs[key]
	changed := job != nil && (job.answer.State != state || job.answer.Image != image || job.answer.Code != code)
	if job != nil {
		job.answer.State, job.answer.Image, job.answer.Code = state, image, code
	}
	r.imageWaves.mu.Unlock()
	if changed && r.obsTopics != nil {
		r.obsTopics.measureNow()
	}
}

// update gives a running fetch what is wanted now; false when there is none.
func (w *imageWaves) update(key string, images []wantedImage) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	job := w.jobs[key]
	if job == nil {
		return false
	}
	if !slices.Equal(job.images, images) {
		job.images = images
		select {
		case job.changed <- struct{}{}:
		default:
		}
	}
	return true
}

func (w *imageWaves) wanted(job *imageWave) []wantedImage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return job.images
}

func (w *imageWaves) add(key string, job *imageWave) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.jobs == nil {
		w.jobs = map[string]*imageWave{}
	}
	w.jobs[key] = job
}

// keep stops the fetches of waves that no longer wait.
func (w *imageWaves) keep(wanted map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, job := range w.jobs {
		if !wanted[key] {
			job.cancel()
			delete(w.jobs, key)
		}
	}
}

// reports are the answers for the node report, in a fixed order, each
// pulling one with how far it is when progress is sent.
func (w *imageWaves) reports(progress bool) []observability.ImageFetch {
	w.mu.Lock()
	defer w.mu.Unlock()
	keys := make([]string, 0, len(w.jobs))
	for key := range w.jobs {
		keys = append(keys, key)
	}
	// The answers that let a wave start go first: a report cut at its
	// limit must not keep a ready wave waiting.
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(fetchRank(w.jobs[a]), fetchRank(w.jobs[b])), strings.Compare(a, b))
	})
	var out []observability.ImageFetch
	for _, key := range keys[:min(len(keys), observability.MaxImageFetches)] {
		job := w.jobs[key]
		answer := job.answer
		if progress && answer.State == observability.FetchPulling {
			answer.Progress = job.progress.read(time.Now())
		}
		out = append(out, answer)
	}
	return out
}

// watchImageAnswers keeps the leader reading the other servers' reports while
// a wave waits for their answers: a server sends its reports only to readers.
func (r *Runtime) watchImageAnswers(ctx context.Context, apps control.Apps) {
	waiting := r.Engine().IsLeader() && slices.ContainsFunc(apps.Records(), func(app control.AppView) bool {
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok {
			return false
		}
		_, _, fetching := e.Fetching()
		return fetching
	})
	r.imageWaves.mu.Lock()
	defer r.imageWaves.mu.Unlock()
	switch {
	case waiting && r.imageWaves.release == nil && r.obsTopics != nil:
		r.refreshObservationPeers(ctx)
		r.imageWaves.release = r.obsTopics.want(true)
	case !waiting && r.imageWaves.release != nil:
		r.imageWaves.release()
		r.imageWaves.release = nil
	}
}

// noteImageAnswers runs the managed step when an arriving report changes a
// server's answers for waiting waves, so the leader starts a wave as soon as
// its images are there.
func (r *Runtime) noteImageAnswers(prior *observability.Report, report observability.Report) {
	if report.Host == nil {
		return
	}
	var before []observability.ImageFetch
	if prior != nil && prior.Host != nil {
		before = prior.Host.Fetches
	}
	if !slices.Equal(answersOnly(before), answersOnly(report.Host.Fetches)) {
		r.waits.Notify(wait.Wake, wakeImageAnswers)
	}
}

// answersOnly is fetches without how far their pulls are: that is no answer
// and must not wake the step.
func answersOnly(fetches []observability.ImageFetch) []observability.ImageFetch {
	out := slices.Clone(fetches)
	for i := range out {
		out[i].Progress = observability.PullProgress{}
	}
	return out
}

func fetchRank(job *imageWave) int {
	if job.answer.State == observability.FetchReady || job.answer.State == observability.FetchUnchecked {
		return 0
	}
	return 1
}

// waveImagesReady is the leader's check before a waiting wave stops its
// originals: every server of the wave answered that it has the images, or
// that it cannot tell. It returns why it waits.
func (r *Runtime) waveImagesReady(ctx context.Context, v cluster.View, tenant, app string, e deployment.Execution) (string, error) {
	wave, images, ok := e.Fetching()
	if !ok {
		return "", nil
	}
	reports, err := r.storedNodeObservations(ctx, v)
	if err != nil {
		return "", err
	}
	now := uint64(time.Now().UnixMilli())
	var waits, unchecked []string
	seen := map[string]bool{}
	for _, image := range images {
		if seen[image.Node] {
			continue
		}
		seen[image.Node] = true
		answer, ok := waveAnswer(reports, image.Node, image.Owner, now, observability.ImageFetch{Tenant: tenant, App: app, Operation: e.ActiveOperation(), Wave: wave, Images: deployment.ImagesDigest(images, image.Node)})
		switch {
		case !ok:
			waits = append(waits, "no answer from "+image.Node)
		case answer.State == observability.FetchPulling:
			waits = append(waits, image.Node+" is getting the images")
		case answer.State == observability.FetchError:
			waits = append(waits, image.Node+" cannot pull "+answer.Image+" ("+answer.Code+")")
		case answer.State == observability.FetchUnchecked:
			unchecked = append(unchecked, answer.Image+" on "+image.Node)
		}
	}
	if len(waits) != 0 {
		return strings.Join(waits, "; "), nil
	}
	for _, at := range unchecked {
		if r.imageWaves.first(e.ActiveOperation() + "\x00" + strconv.Itoa(wave) + "\x00" + at) {
			logsub.Infof(logsub.Engine, "app %s/%s: the old containers stop without a check of image %s: that server cannot pull it before they stop", tenant, app, at)
		}
	}
	return "", nil
}

func (w *imageWaves) first(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.logged[key] {
		return false
	}
	if w.logged == nil || len(w.logged) >= 1024 {
		w.logged = map[string]bool{}
	}
	w.logged[key] = true
	return true
}

// waveAnswer is the server's fresh answer for exactly want's wave.
func waveAnswer(reports []observability.Report, node string, owner [32]byte, now uint64, want observability.ImageFetch) (observability.ImageFetch, bool) {
	for _, report := range reports {
		if report.Node != node || report.Key != owner || report.Host == nil || !access.FreshMillis(report.At, now, observability.MaxImageFetchAge) {
			continue
		}
		for _, f := range report.Host.Fetches {
			if f.Tenant == want.Tenant && f.App == want.App && f.Operation == want.Operation && f.Wave == want.Wave && f.Images == want.Images {
				return f, true
			}
		}
	}
	return observability.ImageFetch{}, false
}
