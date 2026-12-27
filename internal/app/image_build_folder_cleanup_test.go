// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func TestFolderCacheIsStaleOnlyOnWhatTheStateSays(t *testing.T) {
	ref := nodestorage.Reference{Node: "node-a", ID: "data", Generation: 1}
	policy := imagebuild.Policy{Tenant: "team", Nodes: []imagebuild.NodeRoot{{Node: "node-a", Root: ref}}, BuilderImage: "builder-1", Cleanup: imagebuild.CleanupPolicy{UnusedDays: 7}}
	spec := imagebuild.JobSpec{Tenant: "team", Folder: &imagebuild.FolderInput{Root: ref}, Policy: policy}
	book := func(edit func(*control.ImageBuildPolicyRecord)) control.ImageBuildCatalog {
		record := control.ImageBuildPolicyRecord{Spec: policy.Own()}
		if edit != nil {
			edit(&record)
		}
		return control.ImageBuildCatalog{Policies: []control.ImageBuildPolicyRecord{record}}
	}
	const day = 86400
	for name, c := range map[string]struct {
		book control.ImageBuildCatalog
		now  uint64
		want bool
	}{
		"used lately":          {book(nil), 1 + 6*day, false},
		"unused":               {book(nil), 2 + 7*day, true},
		"no unused limit":      {book(func(r *control.ImageBuildPolicyRecord) { r.Spec.Cleanup.UnusedDays = 0 }), 1 + 900*day, false},
		"no policy in state":   {control.ImageBuildCatalog{}, 2, false},
		"policy deleted":       {book(func(r *control.ImageBuildPolicyRecord) { r.Deleted = true }), 2, true},
		"builds elsewhere":     {book(func(r *control.ImageBuildPolicyRecord) { r.Spec.Nodes = nil }), 2, true},
		"other builder image":  {book(func(r *control.ImageBuildPolicyRecord) { r.Spec.BuilderImage = "builder-2" }), 2, true},
		"clock behind lastUse": {book(nil), 0, false},
	} {
		if got := folderCacheStale(c.book, nodestorage.Catalog{}, spec, 1, c.now); (got != "") != c.want {
			t.Error(name, got)
		}
	}
}

func TestForgottenFolderBuildsKeepTheNewestAndEveryLiveCache(t *testing.T) {
	var records []imagebuild.NativeRecord
	add := func(id, repository string, at uint64, closed bool) {
		r := imagebuild.NativeRecord{Spec: imagebuild.JobSpec{Tenant: "team", ID: id, CreatedAt: at, Folder: &imagebuild.FolderInput{}, Context: imagebuild.ContextSpec{Repository: repository}}}
		if closed {
			r.Completion = &imagebuild.JobClosure{}
		}
		records = append(records, r)
	}
	add("running", "app", 1, false)
	add("old-live-cache", "other", 2, true)
	add("old", "app", 3, true)
	for i := range folderBuildsKept {
		add(fmt.Sprintf("new-%d", i), "app", uint64(10+i), true)
	}
	got := forgottenFolderBuilds(records, func(imagebuild.JobSpec) bool { return true })
	if len(got) != 1 || got[0].ID != "old" {
		t.Fatal(got)
	}
	if got = forgottenFolderBuilds(records, func(imagebuild.JobSpec) bool { return false }); len(got) != 2 {
		t.Fatal("a removed cache keeps no record", got)
	}
}

func TestFolderCleanupLeavesARepositoryInUse(t *testing.T) {
	r := &Runtime{}
	if !r.claimFolderRepository("team\x00app") {
		t.Fatal("free repository")
	}
	// The send holds it: the cleanup returns before it reads or deletes
	// anything (no build store is set on this runtime).
	spec := imagebuild.JobSpec{Tenant: "team", Folder: &imagebuild.FolderInput{}, Context: imagebuild.ContextSpec{Repository: "app"}}
	if err := r.removeFolderCache(t.Context(), nodestorage.Catalog{}, spec, "unused", true); err != nil {
		t.Fatal(err)
	}
}

func TestFolderCacheStaysUntilItsStoreIsRemoved(t *testing.T) {
	var removed []string
	failing := errors.New("store not removed")
	err := removeStoreThenCache(func() error { return failing }, func() error {
		removed = append(removed, "cache")
		return nil
	})
	if !errors.Is(err, failing) || removed != nil {
		t.Fatal("the cache record finds the store again", err, removed)
	}
	err = removeStoreThenCache(func() error {
		removed = append(removed, "store")
		return nil
	}, func() error {
		removed = append(removed, "cache")
		return nil
	})
	if err != nil || !slices.Equal(removed, []string{"store", "cache"}) {
		t.Fatal(err, removed)
	}
}

func TestFolderCleanupDeletesNothingWithoutTheLeader(t *testing.T) {
	// No build store is set: a pass that went on would not report an error.
	r := &Runtime{}
	if err := r.cleanFolderBuildsIn(t.Context(), cluster.View{Local: true}, nil); err == nil {
		t.Fatal("a state read without the leader")
	}
}
