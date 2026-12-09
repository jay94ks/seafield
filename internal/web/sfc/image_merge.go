// SPDX-License-Identifier: Apache-2.0

package sfc

import "github.com/jay94ks/seafield/internal/cluster/control"

// ActionSetImageMerge turns merging identical image blobs on or off on one
// server: payload control.ImageMergeChange, Expected the image-merge book's
// revision (devel/design/cluster-images.md step 2b-1).
const ActionSetImageMerge = control.ImageMergeAction
