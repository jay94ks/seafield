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

// openImageBuild opens the native build jobs when this node runs workloads.
func (r *Runtime) openImageBuild() (err error) {
	if r.workload == nil {
		return nil
	}
	r.imageBuild.native, err = imagebuild.OpenNativeJobs(r.reports, r.docker, r.imageBuildAuthority)
	return err
}

// startImageBuild starts imageBuildLoop on r.wg when the build jobs are open.
func (r *Runtime) startImageBuild() {
	if r.imageBuild.native == nil {
		return
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.imageBuildLoop() }()
}

// closeImageBuildContent closes the content cache. Close calls it after the
// workers are joined, under the module lock.
func (r *Runtime) closeImageBuildContent() error {
	r.imageBuild.mu.Lock()
	defer r.imageBuild.mu.Unlock()
	err := r.imageBuild.tree.Close()
	r.imageBuild.tree = nil
	return err
}
