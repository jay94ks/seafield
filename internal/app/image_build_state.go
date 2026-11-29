// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/imagebuild"
)

// imageBuildState is the image build part of the Runtime (R18 S7): native
// build jobs, the content cache and the draft GC cursors. Its zero value is
// ready.
type imageBuildState struct {
	mu     sync.Mutex
	native *imagebuild.NativeJobs
	// shutdownError is written before imageBuildLoop joins r.wg.
	shutdownError error
	err           error
	tree          *imageBuildContentCache
	// draftAfter is guarded by mu; finite GC passes rotate.
	draftAfter string
	// generatedAfter is the same gate's per-context original evidence cursor.
	generatedAfter map[string]string
}
