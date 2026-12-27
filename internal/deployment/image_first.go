// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// FeatureImageFirst is the PlanningContext feature of a begin-app entry that
// uses buildinfo.AppImageFirstV1.
const FeatureImageFirst = "app-image-first"

// FetchImage is one image a server must have before the current wave stops
// its originals.
type FetchImage struct {
	Task, Node string
	Owner      [32]byte
	// Image is the declared reference: a digest, or a tag the deploy
	// resolved.
	Image string
	// Original reports that the Task it replaces runs on the same server, and
	// Source is that Task's object, whose binding holds the registry
	// credentials the server may use before it stops.
	Original bool
	Source   ObjectRef
}

// ImagesDigest names the set of images of a wave on one server.
func ImagesDigest(images []FetchImage, node string) string {
	var refs []string
	for _, image := range images {
		if image.Node == node {
			refs = append(refs, image.Image)
		}
	}
	slices.Sort(refs)
	sum := sha256.Sum256([]byte(strings.Join(slices.Compact(refs), "\n")))
	return hex.EncodeToString(sum[:8])
}

// Fetching returns the images of the wave in phase "fetching"; ok is false in
// any other phase.
func (e Execution) Fetching() (wave int, images []FetchImage, ok bool) {
	r := e.d.Replacement
	if !r.is(phaseFetching) {
		return 0, nil, false
	}
	return r.Wave + 1, e.waveImages(), true
}

// Pulling is Fetching once every image can be named: a server cannot pull
// by a tag the deploy has not resolved yet.
func (e Execution) Pulling() (wave int, images []FetchImage, ok bool) {
	if e.ImagesPending() {
		return 0, nil, false
	}
	return e.Fetching()
}

// waveImages lists the Tasks the current wave starts on each server.
func (e Execution) waveImages() []FetchImage {
	r := e.d.Replacement
	wave := r.Plan.Waves[r.Wave]
	// A server may hold several waves: a Task another wave replaces is its.
	others := map[string]bool{}
	for at, other := range r.Plan.Waves {
		if at != r.Wave {
			for _, key := range other.Tasks {
				others[key] = true
			}
		}
	}
	steps := map[string]Step{}
	for _, step := range e.d.Plan.Steps {
		steps[step.Key] = step
	}
	newWave := newTaskWaves(r.Plan.Waves, steps)
	var out []FetchImage
	for i, step := range e.d.Plan.Steps {
		if step.Kind != "task" || others[step.Key] || !waveHasTask(wave, step) {
			continue
		}
		// A new Task counts only for the wave that starts it.
		if !step.BasePresent && !slices.Contains(wave.Tasks, step.Key) {
			if at, ok := newWave(step.Key, step.Node); ok && at != r.Wave {
				continue
			}
		}
		var service ComposeService
		if json.Unmarshal(step.Goal, &service) != nil || service.Image == "" {
			continue
		}
		previous := e.d.Stages[i].Previous
		image := FetchImage{Task: step.Key, Node: step.Node, Owner: step.Owner, Image: service.Image}
		if previous != nil && previous.Step.Owner == step.Owner {
			image.Original = true
			image.Source = ObjectRef{Key: previous.Step.Key, Generation: previous.Result.Generation, Revision: previous.Result.Revision}
		}
		out = append(out, image)
	}
	return out
}

// waveHasTask reports a Task the wave starts: one it replaces, or a replica
// it adds on the wave's server.
func waveHasTask(wave ReplacementWave, step Step) bool {
	for _, key := range wave.Tasks {
		if key == step.Key {
			return true
		}
	}
	if wave.Node == "" || step.Node != wave.Node {
		return false
	}
	var service ComposeService
	return json.Unmarshal(step.Goal, &service) == nil && service.Sfc.Instance != nil
}

// fetches reports whether the current wave waits for images before it stops
// anything: it stops originals first, and at least one of them is replaced by
// a Task on its own server.
func (e Execution) fetches() bool {
	r := e.d.Replacement
	if r == nil || !r.ImageFirst || r.Plan.Waves[r.Wave].Surge || r.Plan.Waves[r.Wave].Close {
		return false
	}
	for _, image := range e.waveImages() {
		if image.Original {
			return true
		}
	}
	return false
}
