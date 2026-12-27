// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// rootLookup finds a node's storage root in the current catalog.
type rootLookup func(node, id string) (nodestorage.Root, bool)

// imageBuildState is the image build part of the Runtime (R18 S7): native
// build jobs, the content cache and the draft GC cursors. Its zero value is
// ready.
type imageBuildState struct {
	mu     sync.Mutex
	native *imagebuild.NativeJobs
	// resolvers serve the build networks of this node.
	resolvers buildResolvers
	// networkMu serializes making and removing build networks.
	networkMu sync.Mutex
	// shutdownError is written before imageBuildLoop joins r.wg.
	shutdownError error
	err           error
	tree          *imageBuildContentCache
	// draftAfter is guarded by mu; finite GC passes rotate.
	draftAfter string
	// generatedAfter is the same gate's per-context original evidence cursor.
	generatedAfter map[string]string
	// folders admits the builder node's folder transfers; it locks itself.
	folders *imagebuild.FolderStores
	// The folder builds of this node. folderMu guards the maps; quota locks
	// itself.
	folderMu    sync.Mutex
	folderRuns  map[string]*folderRun
	folderSinks map[string]*folderSink
	folderBusy  map[string]bool
	quota       *imagebuild.FolderQuota
	slots       *buildSlots
	// zipSends are the context ZIP sends in progress, by zipSendKey; the value
	// says whether a folder store holds the send's bytes. Guarded by zipMu.
	zipMu    sync.Mutex
	zipSends map[string]bool
	// zipJudge and zipSaving, when set, replace the cluster view and observe
	// the start of a save.
	zipJudge  func(context.Context) (control.ImageBuildCatalog, rootLookup, error)
	zipSaving func()
}

// openImageBuild opens the native build jobs when this node runs workloads.
func (r *Runtime) openImageBuild() (err error) {
	r.imageBuild.folders = imagebuild.NewFolderStores()
	if r.workload == nil {
		return nil
	}
	r.imageBuild.native, err = imagebuild.OpenNativeJobs(r.reports, r.docker, r.imageBuildAuthority)
	if err == nil && r.network != nil && r.reports != nil {
		r.imageBuild.native.UseNetworks(&buildNetworks{r: r})
	}
	if err == nil {
		r.openFolderQuota()
	}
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
