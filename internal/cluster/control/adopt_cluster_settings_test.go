// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func settingItem(t *testing.T, kind, oldID string, data any, replaces string) exportbundle.Adoption {
	t.Helper()
	a := exportbundle.Adoption{Kind: kind, OldID: oldID, OldRevision: 1, BundleID: "bundle-1", Replaces: replaces}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		a.Data = raw
	}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// The checker policy of a tenant and the access settings are adopted once,
// replaced by a later export and taken back, and a setting somebody made or
// changed here is never overwritten.
func TestAdoptCheckerPolicyAndAccessSettings(t *testing.T) {
	f := newBackupCore(t)
	policy := CheckerPolicyAdoption{Tenant: "tenant", Enabled: true, SourceBytes: 262144}
	policy.Execution.MaxConcurrent, policy.Execution.TimeoutMS, policy.Execution.MemoryBytes, policy.Execution.OutputBytes, policy.Execution.ProbeBytes = 1, 30000, 32<<20, 4096, 4096
	policy.Execution.Capabilities = []string{"file"}
	absent := policy
	absent.Tenant = "other"
	f.apply("absent", AdoptCheckerPolicyAction, 0, settingItem(t, "checker-policies", "other", absent, ""), state.NotMet)
	first := settingItem(t, "checker-policies", "tenant", policy, "")
	f.apply("checker", AdoptCheckerPolicyAction, 0, first, state.Applied)
	f.apply("checker-again", AdoptCheckerPolicyAction, 0, first, state.NotMet)
	policy.Execution.TimeoutMS = 1000
	second := settingItem(t, "checker-policies", "tenant", policy, first.Digest)
	f.apply("checker-second", AdoptCheckerPolicyAction, 0, second, state.Applied)
	book, err := f.p.Lifecycles(f.s)
	if got, ok := book.Policy("tenant", 0); err != nil || !ok || got.Execution.TimeoutMS != 1000 || got.Revision != 2 {
		t.Fatalf("policy: %+v %v", got, err)
	}
	listed, err := f.p.Adopted(f.s, "checker-policies")
	if err != nil || listed["tenant"].Digest != second.Digest {
		t.Fatalf("adopted: %+v %v", listed, err)
	}
	f.apply("checker-gone", AdoptCheckerPolicyAction, 0, settingItem(t, "checker-policies", "tenant", nil, second.Digest), state.Applied)
	book, err = f.p.Lifecycles(f.s)
	if _, ok := book.Policy("tenant", 0); err != nil || ok {
		t.Fatal("the policy remains", err)
	}

	clock := settingItem(t, "access-settings", "clock", AccessSettingAdoption{Setting: "clock", SkewSeconds: 45}, "")
	f.apply("clock", AdoptAccessSettingAction, 0, clock, state.Applied)
	tokens := settingItem(t, "access-settings", "tokens", AccessSettingAdoption{Setting: "tokens", AccessTokenSeconds: 7200}, "")
	f.apply("tokens", AdoptAccessSettingAction, 0, tokens, state.Applied)
	c := f.catalog()
	if c.Clock().SkewSeconds != 45 || c.Access().AccessTokenSeconds != 7200 {
		t.Fatalf("settings: %+v %+v", c.Clock(), c.Access())
	}
	stranger := settingItem(t, "access-settings", "volume-file-grant/tenant/app/data/nobody/", AccessSettingAdoption{Setting: "volume-file-grant", Tenant: "tenant", App: "app", Volume: "data", Prefix: "/", User: "nobody"}, "")
	f.apply("stranger", AdoptAccessSettingAction, 0, stranger, state.NotMet)
	// A change made here keeps the adoption from taking it back.
	f.apply("set-clock", ClockSkewAction, c.Clock().Revision, ClockSkewChange{Seconds: 60}, state.Applied)
	f.apply("clock-gone", AdoptAccessSettingAction, 0, settingItem(t, "access-settings", "clock", nil, clock.Digest), state.NotMet)
	f.apply("tokens-gone", AdoptAccessSettingAction, 0, settingItem(t, "access-settings", "tokens", nil, tokens.Digest), state.Applied)
	if c = f.catalog(); c.Access().Revision != 0 || c.Clock().SkewSeconds != 60 {
		t.Fatalf("after: %+v %+v", c.Clock(), c.Access())
	}
}

// A build policy and a context come over with this cluster's storage root
// beside the names of the item, survive a reload of the books, and are taken
// back context first.
func TestAdoptImageBuildSettings(t *testing.T) {
	f, registry := registryFixture(t)
	f.apply("admin", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a"}, 1), state.Applied)
	f.apply("manager", "put-registry", 0, RegistryPut{registry}, state.Applied)
	f.apply("admin", "add-node-storage", 0, nodestorage.Definition{Node: "node-a", ID: "hdd", Path: "/mnt/hdd", Tenants: []string{"tenant"}}, state.Applied)
	f.observe()
	root := f.root().Reference(f.p.Cluster)
	node := BuildRootName{Node: "node-a", Root: "hdd"}
	policyData := BuildPolicyAdoption{Tenant: "tenant", Nodes: []BuildRootName{node}, Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 128 << 20, WorkspaceBytes: 1 << 30, CacheBytes: 1 << 30, Registry: registry.ID, Platforms: []string{"linux/amd64"}, BuilderImage: "docker.io/moby/buildkit:v0.35", Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 7}}
	spec := imagebuild.Policy{Schema: 1, Tenant: "tenant", Nodes: []imagebuild.NodeRoot{{Node: "node-a", Root: root}}, Concurrency: 1, Seconds: 600, CPUMillis: 1000, MemoryBytes: 128 << 20, WorkspaceBytes: 1 << 30, CacheBytes: 1 << 30, Registry: registry.ID, Platforms: []string{"linux/amd64"}, BuilderImage: "docker.io/moby/buildkit:v0.35", Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 7}}
	wrong := spec
	wrong.Concurrency = 2
	policyItem := settingItem(t, "image-build-policies", "tenant", policyData, "")
	f.apply("admin", AdoptImageBuildPolicyAction, 0, ImageBuildPolicyAdopt{Item: policyItem, Spec: &wrong}, state.NotMet)
	f.apply("admin", AdoptImageBuildPolicyAction, 0, ImageBuildPolicyAdopt{Item: policyItem, Spec: &spec}, state.Applied)

	context := imagebuild.ContextSpec{Tenant: "tenant", ID: "site", Kind: "upload", Root: root, Dockerfile: "Dockerfile", Repository: "team/app", Tags: []string{"latest"}, Platforms: []string{"linux/amd64"}}
	contextData := BuildContextAdoption{Tenant: "tenant", ID: "site", Kind: "upload", Root: node, Dockerfile: "Dockerfile", Repository: "team/app", Tags: []string{"latest"}, Platforms: []string{"linux/amd64"}}
	contextItem := settingItem(t, "image-build-contexts", "tenant/site", contextData, "")
	f.apply("admin", AdoptImageBuildContextAction, 0, ImageBuildContextAdopt{Item: contextItem, Spec: &context}, state.Applied)
	b, err := f.p.ImageBuilds(f.s)
	got, ok := b.Context("tenant", "site")
	if err != nil || !ok || got.Adopted == nil || got.Spec.Repository != "team/app" {
		t.Fatalf("context: %+v %v", got, err)
	}
	// Removed and made again with another kind in the old cluster, between
	// two exports: with no build version it replaces the adoption.
	remade, remadeData := context, contextData
	remade.Kind, remadeData.Kind = "draft", "draft"
	remadeItem := settingItem(t, "image-build-contexts", "tenant/site", remadeData, contextItem.Digest)
	before := got.DataGeneration
	f.apply("admin", AdoptImageBuildContextAction, 0, ImageBuildContextAdopt{Item: remadeItem, Spec: &remade}, state.Applied)
	b, err = f.p.ImageBuilds(f.s)
	got, ok = b.Context("tenant", "site")
	if err != nil || !ok || got.Spec.Kind != "draft" || got.DataGeneration <= before {
		t.Fatalf("remade context: %+v %v", got, err)
	}
	context, contextItem = remade, remadeItem
	// The adopted definition is what a set command would have left: a later
	// put changes it as any other.
	context.Tags = []string{"v2"}
	f.apply("manager", "put-build-context", got.Revision, ImageBuildContextPut{context}, state.Applied)
	gone := settingItem(t, "image-build-contexts", "tenant/site", nil, contextItem.Digest)
	f.apply("admin", AdoptImageBuildContextAction, 0, ImageBuildContextAdopt{Item: gone}, state.NotMet)
	f.apply("manager", "delete-build-context", got.Revision+1, ImageBuildSelection{Tenant: "tenant", ID: "site"}, state.Applied)
	f.apply("admin", AdoptImageBuildPolicyAction, 0, ImageBuildPolicyAdopt{Item: settingItem(t, "image-build-policies", "tenant", nil, policyItem.Digest)}, state.Applied)
	b, err = f.p.ImageBuilds(f.s)
	if r, _ := b.Policy("tenant"); err != nil || !r.Deleted {
		t.Fatalf("policy: %+v %v", r, err)
	}
}

func (f *backupCoreFixture) catalog() access.Catalog {
	f.t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// The items the release's exporter wrote decode into what this build adopts.
func TestAdoptReadsTheReleaseSettingItems(t *testing.T) {
	targets := map[string]func() any{
		"checker-policies":     func() any { return new(CheckerPolicyAdoption) },
		"image-build-policies": func() any { return new(BuildPolicyAdoption) },
		"image-build-contexts": func() any { return new(BuildContextAdoption) },
		"access-settings":      func() any { return new(AccessSettingAdoption) },
	}
	for kind, target := range targets {
		raw, err := os.ReadFile("../../../cmd/sfcli/testdata/bundle-0.1.2/" + kind + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var items []struct{ Data json.RawMessage }
		if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
			t.Fatal(kind, err)
		}
		for _, item := range items {
			var compact bytes.Buffer
			if err := json.Compact(&compact, item.Data); err != nil || !strictAdoptData(compact.Bytes(), target()) {
				t.Errorf("%s: %s does not decode", kind, item.Data)
			}
		}
	}
}
