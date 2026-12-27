// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

func folderTestSpec(id string) imagebuild.JobSpec {
	return imagebuild.JobSpec{Tenant: "tenant-a", ID: id, Folder: &imagebuild.FolderInput{}}
}

func TestFolderRunsAreOnePerBuildID(t *testing.T) {
	r := &Runtime{}
	spec := folderTestSpec("build-1")
	if !r.addFolderRun(imagebuild.JobRun{Spec: spec, Revision: 1, Phase: "queued"}, nil) || r.addFolderRun(imagebuild.JobRun{Spec: spec}, nil) {
		t.Fatal("a running build ID was admitted twice")
	}
	other := spec
	other.Folder = &imagebuild.FolderInput{Entries: 2}
	if _, found := r.folderRunOf(other); found {
		t.Fatal("another job was given the run of the ID")
	}
	r.removeFolderRun(spec)
	if _, found := r.folderRunOf(spec); found {
		t.Fatal("a removed run stayed")
	}
}

func TestFolderBaseQueryNamesThePermitAndTheFrozenDigest(t *testing.T) {
	r := &Runtime{}
	spec := folderTestSpec("build-1")
	source := imagebuild.Source{Kind: "from", Platform: "linux/amd64", Reference: "registry.example/base:1"}
	run := imagebuild.JobRun{Spec: spec, Revision: 2, Phase: "running", Inputs: []imagebuild.FrozenSource{{Source: source, Image: "registry.example/base@sha256:01"}}}
	permit := &buildpermit.Signed{}
	r.addFolderRun(run, permit)
	q, err := r.folderBaseQuery(spec, control.ImageBuildBaseQuery{Source: source})
	if err != nil || q.Permit != permit || q.Pinned != run.Inputs[0].Image {
		t.Fatal(q, err)
	}
	// A build left by an earlier process has no permit: it reads nothing.
	r.removeFolderRun(spec)
	r.addFolderRun(run, nil)
	if _, err := r.folderBaseQuery(spec, control.ImageBuildBaseQuery{Source: source}); err == nil {
		t.Fatal("a build without a permit read a source")
	}
}
