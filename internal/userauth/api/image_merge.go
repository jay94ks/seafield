// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ImageMergeMethod reads which servers merge identical image blobs into
// their cluster image store. A system administrator only. Changes are the
// management change set-image-merge.
var ImageMergeMethod = Method[control.ImageMergeQuery, control.ImageMergeView]{Name: "image-merge"}
