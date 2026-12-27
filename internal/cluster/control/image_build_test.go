// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func imageBuildFixture(t *testing.T) (*nodeStorageFixture, imagebuild.ContextSpec) {
	t.Helper()
	f, registry := registryFixture(t)
	// Build CPU policy uses actual NanoCPU just like real Task reservations;
	// the registry-only fixture deliberately uses tiny abstract test budgets.
	for _, tenant := range []string{"", "tenant"} {
		resources, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		limit, ok := resources.Quotas.Limit(tenant, "node-a")
		if !ok {
			t.Fatal("missing fixture quota")
		}
		expected := limit.Revision
		limit.Revision, limit.Capacity.CPU = 0, 10_000_000_000
		f.apply("admin", "set-node-quota", expected, limit, state.Applied)
	}
	f.apply("manager", "put-registry", 0, RegistryPut{registry}, state.Applied)
	f.apply("admin", "add-node-storage", 0, nodestorage.Definition{Node: "node-a", ID: "hdd", Path: "/mnt/hdd", Tenants: []string{"tenant"}}, state.Applied)
	f.observe()
	root := f.root().Reference(f.p.Cluster)
	policy := imagebuild.Policy{Schema: 1, Tenant: "tenant", Nodes: []imagebuild.NodeRoot{{Node: "node-a", Root: root}}, Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 128 << 20, WorkspaceBytes: 1 << 30, CacheBytes: 1 << 30, Registry: registry.ID, Platforms: []string{"linux/amd64"}, BuilderImage: "docker.io/moby/buildkit@sha256:" + strings.Repeat("a", 64), Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 7}}
	f.apply("manager", "set-image-build-policy", 0, ImageBuildPolicyPut{policy}, state.Applied)
	spec := imagebuild.ContextSpec{Tenant: "tenant", ID: "source", Kind: "upload", Root: root, Dockerfile: "Dockerfile", Repository: "team/app", Tags: []string{"context-{version}"}, Platforms: []string{"linux/amd64"}}
	f.apply("manager", "put-build-context", 0, ImageBuildContextPut{spec}, state.Applied)
	return f, spec
}

// publishTestVersion makes one version of an upload context from an archive the
// builder node reports as saved. edit may change what the node found in it.
func publishTestVersion(t *testing.T, f *nodeStorageFixture, contextID, id string, data []byte, edit func(*imagebuild.SealReceipt)) imagebuild.SealReceipt {
	t.Helper()
	b, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	build, ok := b.Context("tenant", contextID)
	policy, configured := b.Policy("tenant")
	if !ok || !configured {
		t.Fatal("missing build context or policy")
	}
	spec := build.Spec
	plan := imagebuild.ZIPSavePlan{Schema: 1, Tenant: "tenant", Context: contextID, ID: id, Creator: "manager", Root: spec.Root, ContextRevision: build.Revision, PolicyRevision: policy.Revision, Dockerfile: spec.Dockerfile, ExpandedLimit: policy.Spec.WorkspaceBytes, Length: int64(len(data)), Digest: sha256.Sum256(data), CreatedAt: 1, ExpiresAt: 1000}
	saved := zipSavedFactFixture(f, plan)
	if edit != nil {
		edit(&saved.Fact)
		saved.Fact.Signature = ed25519.Sign(f.node, imagebuild.SealReceiptBytes(saved.Fact))
		saved.Signature = ed25519.Sign(f.node, imagebuild.SavedZIPBytes(saved))
	}
	f.apply("manager", "publish-build-zip", plan.ContextRevision, ImageBuildZIPPublish{Tenant: "tenant", Context: contextID, Saved: saved}, state.Applied)
	return saved.Fact
}

func TestImageBuildPagesAreBoundAndNoForeignTenantOrRawInput(t *testing.T) {
	f, spec := imageBuildFixture(t)
	for i := 0; i < 9; i++ {
		spec.ID = fmt.Sprintf("source-%02d", i)
		f.apply("manager", "put-build-context", 0, ImageBuildContextPut{spec}, state.Applied)
	}
	q := ImageBuildQuery{Part: "contexts"}
	page, err := f.p.ImageBuildPage(f.s, f.sessions["manager"], 2, "tenant", q, "")
	if err != nil || len(page.Contexts) != 8 || page.Next == "" {
		t.Fatal("page", page, err)
	}
	next, err := f.p.ImageBuildPage(f.s, f.sessions["manager"], 2, "tenant", q, page.Next)
	if err != nil || len(next.Contexts) != 2 || next.Next != "" {
		t.Fatal("continuation", next, err)
	}
	if _, err := f.p.ImageBuildPage(f.s, f.sessions["manager"], 2, "foreign", q, page.Next); err == nil {
		t.Fatal("cross-tenant cursor accepted")
	}
	spec.ID = "newer"
	f.apply("manager", "put-build-context", 0, ImageBuildContextPut{spec}, state.Applied)
	if _, err := f.p.ImageBuildPage(f.s, f.sessions["manager"], 2, "tenant", q, page.Next); err == nil {
		t.Fatal("changed snapshot accepted")
	}
}
