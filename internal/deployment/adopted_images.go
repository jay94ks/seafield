// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
)

// An app registered from an export keeps, until a deployment of it has
// succeeded, the digest each service that names a tag ran in the old cluster.
// A deployment in that time makes its containers from those digests, so a tag
// that has moved since starts no other image; it asks no registry for them.

// AdoptedImage is one such digest: Task is a service ("web") or one Task of it
// ("web/node/r1"), Ref the normalized tag and Digest the manifest reference.
type AdoptedImage struct{ Task, Ref, Digest string }

// Valid says whether a is a tag, a Task and a digest of the tag's repository.
func (a AdoptedImage) Valid() bool {
	ref, ok := TagReference(a.Ref)
	return ok && ref == a.Ref && a.Task != "" && len(a.Task) <= 512 && tagInstance(a.Ref, a.Digest) &&
		(ImageResolution{Ref: a.Ref, Digest: a.Digest}).valid()
}

// adoptedDigest is the digest for the Task named task whose service names
// image: the entry of that Task, else the one of its service; "" when there is
// none for this tag.
func adoptedDigest(images []AdoptedImage, task, image string) string {
	ref, ok := TagReference(image)
	if !ok || len(images) == 0 {
		return ""
	}
	service, _, _ := strings.Cut(task, "/")
	for _, name := range []string{task, service} {
		if i := slices.IndexFunc(images, func(a AdoptedImage) bool { return a.Task == name && a.Ref == ref }); i >= 0 {
			return images[i].Digest
		}
	}
	return ""
}

// AdoptedDigest is the digest a deployment of an adopted app makes the Task
// named task from, when its service names image; "" when none is known.
func AdoptedDigest(images []AdoptedImage, task, image string) string {
	return adoptedDigest(images, task, image)
}

// PinnedImage is the digest the step's Task is made from, "" when the deploy
// resolves its tag or it names none.
func (e Execution) PinnedImage(key string) string {
	if i := e.index(key); i >= 0 {
		return e.d.Plan.Steps[i].Pinned
	}
	return ""
}
