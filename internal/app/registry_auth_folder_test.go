// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/registry"
)

// The permit's repository is read without being named only in the policy's
// registry.
func TestFolderPullOfTheRepositoryIsInThePolicyRegistry(t *testing.T) {
	policy := imagebuild.Policy{Registry: "main"}
	permit := buildpermit.Permit{Repository: "team/app", Images: []string{"other.example/team/base:1"}}
	run := func(id, authority string) (ref control.RegistryRunRef) {
		ref.Spec.ID, ref.Spec.Authority = id, authority
		return ref
	}
	pull := registry.Permission{Action: "pull", Repository: "team/app"}
	if why := folderRegistryUse(policy, permit, run("main", "main.example"), pull); why != "" {
		t.Fatal(why)
	}
	if folderRegistryUse(policy, permit, run("other", "other.example"), pull) == "" {
		t.Fatal("the same name of another registry was read")
	}
	pull.Repository = "team/base"
	if why := folderRegistryUse(policy, permit, run("other", "other.example"), pull); why != "" {
		t.Fatal(why)
	}
}
