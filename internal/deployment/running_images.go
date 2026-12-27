// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
)

// RunningImage is the image one Task that names a tag runs: Task is its ID in
// the app ("service" or "service/node/rN"), Ref the normalized tag and Digest
// the manifest reference its container was made from, "" when unknown.
type RunningImage struct{ Task, Ref, Digest string }

// RunningImages lists them in Task order. A Task whose newest container is not
// healthy while the original is still held runs the original's image.
func (a Inventory) RunningImages() []RunningImage {
	prefix := "workload/task/" + a.d.Tenant + "/" + a.d.App + "/"
	execution, active := a.Execution()
	var out []RunningImage
	for _, c := range a.d.Claims {
		ref, tag := stepImage(c.Step)
		id, mine := strings.CutPrefix(c.Step.Key, prefix)
		if !tag || !mine || c.Removed {
			continue
		}
		fact := c.Observation
		var stage *StageRecord
		if active {
			if i := execution.index(c.Step.Key); i >= 0 {
				stage = &execution.d.Stages[i]
			}
		}
		// A removed original is a container that is gone: it only stays in
		// the execution's record.
		if stage != nil && (fact == nil || !fact.Healthy) {
			if p := stage.Previous; p != nil && !p.Removed && p.Observation != nil {
				fact = p.Observation
				if was, ok := stepImage(p.Step); ok {
					ref = was
				}
			}
		}
		// A kept Task's claim holds the observation it was claimed with; the
		// current stage may hold a later one of the same container.
		if stage != nil && (fact == nil || fact.TaskFact == nil || fact.TaskFact.ImageDigest == "") {
			if o := stage.Observation; o != nil && fact != nil && o.Native == c.Native && fact == c.Observation {
				fact = o
			}
		}
		image := RunningImage{Task: id, Ref: ref}
		if fact != nil && fact.TaskFact != nil {
			image.Digest = fact.TaskFact.ImageDigest
		}
		out = append(out, image)
	}
	slices.SortFunc(out, func(a, b RunningImage) int { return strings.Compare(a.Task, b.Task) })
	return out
}
