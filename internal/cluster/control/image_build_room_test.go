// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// roomCatalog is one context with n finished builds: each an upload, a
// version and a job.
func roomCatalog(n int) ImageBuildCatalog {
	var b ImageBuildCatalog
	ctx := ImageBuildContextRecord{NextVersion: uint64(n)}
	ctx.Spec.Tenant, ctx.Spec.ID = "tenant", "web"
	b.Contexts = append(b.Contexts, ctx)
	for i := 1; i <= n; i++ {
		upload := fmt.Sprintf("u-%04d", i)
		id := [32]byte{byte(i >> 8), byte(i)}
		u := ImageBuildUploadRecord{Closed: true, Version: id}
		u.Scope.Tenant, u.Scope.Context, u.Scope.Upload = "tenant", "web", upload
		v := ImageBuildVersionRecord{Tenant: "tenant", Context: "web", Upload: upload, Number: uint64(i), ID: id}
		v.Origin.At = int64(i)
		j := ImageBuildJobRecord{}
		j.Run.Spec.Tenant, j.Run.Spec.ID, j.Run.Spec.Version = "tenant", fmt.Sprintf("job-%04d", i), id
		j.Run.Spec.Context.ID = "web"
		j.Run.Closure = &imagebuild.JobClosure{}
		b.Uploads, b.Versions, b.Jobs = append(b.Uploads, u), append(b.Versions, v), append(b.Jobs, j)
	}
	return b
}

// Over the retire mark the oldest finished build retires; once its owner
// reclaims the archive the whole chain leaves the catalog. The newest
// version of a context and builds still running never go (근본 수정 6).
func TestImageBuildCatalogRetiresAndCollectsOldestBuild(t *testing.T) {
	n := imageBuildRetireAt/3 + 1
	b := roomCatalog(n)
	writes := map[string][]byte{}
	if !b.makeRoom(writes) {
		t.Fatal("room refused")
	}
	v, _ := b.Version("tenant", [32]byte{0, 1})
	j, _ := b.Job("tenant", "job-0001")
	if !v.Deleted || !v.Retired || !j.Deleted || !j.Retired || v.DeletedBy != nil {
		t.Fatalf("oldest build not retired: version %+v job deleted=%v retired=%v", v.Deleted, j.Deleted, j.Retired)
	}
	if writes[buildRecordKey("version", "tenant", buildVersionName(v.ID))] == nil || writes[buildRecordKey("job", "tenant", "job-0001")] == nil {
		t.Fatal("retirement not written")
	}
	if other, _ := b.Version("tenant", [32]byte{0, 2}); other.Deleted {
		t.Fatal("more than one build retired in one command")
	}

	// The owner reclaims the archive; the next write collects the chain.
	for i := range b.Uploads {
		if b.Uploads[i].Scope.Upload == "u-0001" {
			b.Uploads[i].Reclaimed = &imagebuild.ReclaimReceipt{}
		}
	}
	before := b.records()
	writes = map[string][]byte{}
	if !b.makeRoom(writes) {
		t.Fatal("room refused")
	}
	if _, ok := b.Version("tenant", [32]byte{0, 1}); ok {
		t.Fatal("reclaimed retired version not collected")
	}
	if _, ok := b.Job("tenant", "job-0001"); ok {
		t.Fatal("retired job not collected")
	}
	if _, ok := b.Upload("tenant", "u-0001"); ok {
		t.Fatal("reclaimed upload not collected")
	}
	if b.records() != before-3 {
		t.Fatalf("records %d, want %d", b.records(), before-3)
	}
	for _, key := range []string{buildRecordKey("version", "tenant", buildVersionName([32]byte{0, 1})), buildRecordKey("job", "tenant", "job-0001"), buildRecordKey("upload", "tenant", "u-0001")} {
		if raw, ok := writes[key]; !ok || raw != nil {
			t.Fatalf("%s not deleted in writes", key)
		}
	}
}

func TestImageBuildCatalogKeepsNewestAndRunningBuilds(t *testing.T) {
	b := roomCatalog(2)
	for len(b.Policies) < maxImageBuildRecords-6 {
		b.Policies = append(b.Policies, ImageBuildPolicyRecord{})
	}
	b.Jobs[0].Run.Closure = nil // version 1 still building
	writes := map[string][]byte{}
	b.makeRoom(writes)
	for _, v := range b.Versions {
		if v.Deleted {
			t.Fatalf("version %d retired: running job or newest of its context", v.Number)
		}
	}
	b.Policies = append(b.Policies, ImageBuildPolicyRecord{}, ImageBuildPolicyRecord{})
	if b.makeRoom(map[string][]byte{}) {
		t.Fatal("a catalog over its limit with nothing to let go made room")
	}
}

// A deleted build whose newest version number fences the context, or whose
// job a cache prune names, is kept.
func TestImageBuildCatalogKeepsFencesAndNamedJobs(t *testing.T) {
	b := roomCatalog(3)
	for len(b.Policies) < imageBuildRetireAt {
		b.Policies = append(b.Policies, ImageBuildPolicyRecord{})
	}
	for i := range b.Versions {
		b.Versions[i].Deleted = true
		b.Jobs[i].Deleted = true
		b.Uploads[i].Reclaimed = &imagebuild.ReclaimReceipt{}
	}
	b.CachePrunes = append(b.CachePrunes, ImageBuildCachePruneRecord{Source: "job-0001", State: "queued", Origin: UserOperation{Change: Change{Payload: []byte(`{"Tenant":"tenant","ID":"p1"}`)}}})
	b.makeRoom(map[string][]byte{})
	if _, ok := b.Job("tenant", "job-0001"); !ok {
		t.Fatal("job named by a pending cache prune was collected")
	}
	if _, ok := b.Job("tenant", "job-0002"); ok {
		t.Fatal("unreferenced deleted build kept")
	}
	if _, ok := b.Version("tenant", [32]byte{0, 3}); !ok {
		t.Fatal("newest version number of the context was collected")
	}
}

// The same through the real reducer, signatures and state checks: a
// retired build is a valid stored catalog, and once its archive is
// reclaimed the next catalog write collects it.
func TestImageBuildRetirementThroughReducer(t *testing.T) {
	old := imageBuildRetireAt
	imageBuildRetireAt = 0
	defer func() { imageBuildRetireAt = old }()
	f, plan := buildJobFixture(t)
	f.apply("manager", "begin-image-build", 0, plan.Change, state.Applied)
	f.apply("manager", "cancel-image-build", 1, ImageBuildJobSelection{Tenant: "tenant", ID: plan.Spec.ID}, state.Applied)
	closure := buildJobClosure(f, plan.Spec, "CANCELLED")
	buildJobReportFixture(t, f, ImageBuildJobReport{Job: plan.Spec.ID, Action: "complete", Closure: &closure}, state.Applied)

	data := []byte("a second native artifact")
	f.apply("manager", "begin-build-zip-upload", 0, ImageBuildUploadBegin{Tenant: "tenant", Context: "source", Upload: "second", Length: int64(len(data)), Digest: sha256.Sum256(data), ExpiresAt: 1000}, state.Applied)
	f.apply("manager", "put-build-zip-part", 1, buildTestPart(t, f, "second", 0, data), state.Applied)
	seal := buildTestSeal(t, f, "second")
	f.apply("manager", "upload-build-zip", 2, ImageBuildZIPConsume{Tenant: "tenant", ID: "source", Upload: "second", Fact: seal}, state.Applied)

	// Version 2 now replaces version 1: the next catalog write retires it.
	f.apply("manager", "begin-build-zip-upload", 0, ImageBuildUploadBegin{Tenant: "tenant", Context: "source", Upload: "third", Length: int64(len(data)), Digest: sha256.Sum256(data), ExpiresAt: 1000}, state.Applied)
	book, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := book.Version("tenant", plan.Spec.Version)
	job, _ := book.Job("tenant", plan.Spec.ID)
	if !v.Retired || !v.Deleted || !job.Retired || !job.Deleted {
		t.Fatalf("version 1 not retired: version %v/%v job %v/%v", v.Deleted, v.Retired, job.Deleted, job.Retired)
	}
	if latest, _ := book.Version("tenant", imagebuild.VersionID(seal)); latest.Deleted {
		t.Fatal("the newest version retired")
	}

	upload, _ := book.Upload("tenant", "retained")
	reclaimed := imagebuild.ReclaimReceipt{Schema: 1, Scope: upload.Scope.Hash(), Version: upload.Version, Native: sha256.Sum256([]byte("injected original artifact closure")), At: 5}
	reclaimed.Signature = ed25519.Sign(f.node, imagebuild.ReclaimReceiptBytes(reclaimed))
	imageBuildOwnerTestReport(t, f, ImageBuildOwnerReport{Tenant: "tenant", Upload: "retained", Action: "reclaimed", Reclaimed: &reclaimed}, state.Applied)
	f.apply("manager", "begin-build-zip-upload", 0, ImageBuildUploadBegin{Tenant: "tenant", Context: "source", Upload: "fourth", Length: int64(len(data)), Digest: sha256.Sum256(data), ExpiresAt: 1000}, state.Applied)
	book, err = f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := book.Version("tenant", plan.Spec.Version); ok {
		t.Fatal("reclaimed retired version not collected")
	}
	if _, ok := book.Job("tenant", plan.Spec.ID); ok {
		t.Fatal("retired job not collected")
	}
	if _, ok := book.Upload("tenant", "retained"); ok {
		t.Fatal("reclaimed upload not collected")
	}
}
