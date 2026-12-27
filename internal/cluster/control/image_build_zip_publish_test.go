// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/reconcile"
)

func zipPublicationFixture(t *testing.T) (*nodeStorageFixture, ImageBuildZIPPublish) {
	t.Helper()
	f, spec := imageBuildFixture(t)
	spec.ID, spec.Kind = "zip-source", "upload"
	f.apply("manager", "put-build-context", 0, ImageBuildContextPut{Spec: spec}, state.Applied)
	b, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	context, _ := b.Context("tenant", spec.ID)
	policy, _ := b.Policy("tenant")
	plan := imagebuild.ZIPSavePlan{Schema: 1, Tenant: "tenant", Context: spec.ID, ID: "zip-one", Creator: "manager", Root: spec.Root, ContextRevision: context.Revision, PolicyRevision: policy.Revision, Dockerfile: spec.Dockerfile, ExpandedLimit: policy.Spec.WorkspaceBytes, Length: 100, Digest: [32]byte{8}, CreatedAt: 1, ExpiresAt: 1000}
	return f, ImageBuildZIPPublish{Tenant: "tenant", Context: spec.ID, Saved: zipSavedFactFixture(f, plan)}
}

func zipSavedFactFixture(f *nodeStorageFixture, plan imagebuild.ZIPSavePlan) imagebuild.SavedZIP {
	scope := plan.ArchiveScope()
	fact := imagebuild.SealReceipt{Schema: 1, Scope: scope.Hash(), ZIP: scope.Digest, Tree: [32]byte{7}, Entries: 1, ExpandedBytes: 13}
	fact.Signature = ed25519.Sign(f.node, imagebuild.SealReceiptBytes(fact))
	saved := imagebuild.SavedZIP{Schema: 1, Plan: plan, Scope: scope, Fact: fact}
	saved.Signature = ed25519.Sign(f.node, imagebuild.SavedZIPBytes(saved))
	return saved
}

func TestZIPPublicationMakesOneVersion(t *testing.T) {
	f, q := zipPublicationFixture(t)
	f.apply("manager", "publish-build-zip", q.Saved.Plan.ContextRevision, q, state.Applied)
	b, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := b.Upload(q.Tenant, q.Saved.Scope.Upload)
	v, found := b.Version(q.Tenant, imagebuild.VersionID(q.Saved.Fact))
	if !ok || !found || v.Number != 1 || v.Commit != "" || !b.ArtifactReferenced(u) || !validBuildVersionOrigin(v, u, f.p.Cluster) {
		t.Fatal("saved ZIP did not become a version", ok, found)
	}
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := state.Decode(raw)
	if err != nil || f.p.Validate(state.State{}, restored, state.Command{}) != nil {
		t.Fatal("ZIP publication restore", err)
	}
	versions, err := f.p.ImageBuildPage(restored, f.sessions["manager"], 2, "tenant", ImageBuildQuery{Part: "versions", ID: q.Context}, "")
	if err != nil || len(versions.Versions) != 1 {
		t.Fatal(versions, err)
	}
	public, _ := json.Marshal(versions)
	if bytes.Contains(public, []byte("Signature")) || bytes.Contains(public, []byte("Session")) {
		t.Fatal("public page leaks accepted grant")
	}
	f.apply("manager", "publish-build-zip", q.Saved.Plan.ContextRevision, q, state.ConditionFailed)
	b, err = f.p.ImageBuilds(f.s)
	if err != nil || len(b.Versions) != 1 {
		t.Fatal("the same evidence made a second version", err)
	}
}

func TestZIPPublicationRefusals(t *testing.T) {
	for _, kind := range []string{"another-user", "another-context", "another-tenant", "expired", "revision", "size", "hash", "key"} {
		t.Run(kind, func(t *testing.T) {
			f, q := zipPublicationFixture(t)
			actor := "manager"
			expected := q.Saved.Plan.ContextRevision
			want := state.Forbidden
			switch kind {
			case "another-user":
				actor, want = "admin", state.Invalid
			case "another-context":
				q.Context = "uploads"
			case "another-tenant":
				q.Tenant = "other"
			case "expired":
				p := q.Saved.Plan
				p.ExpiresAt = 2
				q.Saved, want = zipSavedFactFixture(f, p), state.Invalid
			case "revision":
				expected, want = expected+1, state.Invalid
			case "size":
				q.Saved.Plan.Length++
			case "hash":
				q.Saved.Plan.Digest[0] ^= 1
			case "key":
				_, other, _ := ed25519.GenerateKey(nil)
				q.Saved.Signature = ed25519.Sign(other, imagebuild.SavedZIPBytes(q.Saved))
			}
			f.apply(actor, "publish-build-zip", expected, q, want)
			b, err := f.p.ImageBuilds(f.s)
			if err != nil || len(b.Versions) != 0 || len(b.Uploads) != 0 {
				t.Fatal("a refused ZIP save published partial state", err)
			}
		})
	}
}

func TestUnpublishedZIPIsCollectedOnlyAfterItsExpiry(t *testing.T) {
	f, q := zipPublicationFixture(t)
	plan := q.Saved.Plan
	a := imagebuild.GeneratedArtifact{Scope: q.Saved.Scope, ZIP: &plan}
	book, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	owner := plan.Root.Key
	for _, now := range []int64{2, int64(plan.ExpiresAt) + zipExpiryMargin} {
		if _, err := book.GeneratedArchiveGrant(f.p.Cluster, owner, a, now, 1, 1); !errors.Is(err, reconcile.ErrPending) {
			t.Fatal("collected while it can still be published", now, err)
		}
	}
	g, err := book.GeneratedArchiveGrant(f.p.Cluster, owner, a, int64(plan.ExpiresAt)+zipExpiryMargin+1, 1, 1)
	if err != nil || !g.Expired || !g.Valid() {
		t.Fatal("expired save not collected", err)
	}
	f.apply("manager", "publish-build-zip", plan.ContextRevision, q, state.Applied)
	book, err = f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := book.GeneratedArchiveGrant(f.p.Cluster, owner, a, int64(plan.ExpiresAt)+zipExpiryMargin+1, 2, 1); !errors.Is(err, imagebuild.ErrUsed) {
		t.Fatal("published archive collected", err)
	}
}
