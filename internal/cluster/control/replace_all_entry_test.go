// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// replaceAllUpload plans and uploads the gateway app with the replace-all
// request set.
func replaceAllUpload(t *testing.T, f *backupCoreFixture, request bool, opts AppPlanOptions) (AppBegin, error) {
	t.Helper()
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: gatewayDiffDocument("node-a"), Project: "gw", Deployment: "deploy", ReplaceAll: request}, opts)
	if err != nil {
		return AppBegin{}, err
	}
	f.apply("gw-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", ID: "gw-up", Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for index, start := 0, 0; start < len(raw); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("gw-part-%d", index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "gw-up", Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	return AppBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", Upload: "gw-up", Operation: "gw-op"}, nil
}

func replaceAllFeatures(t *testing.T, names ...buildinfo.Feature) buildinfo.Features {
	t.Helper()
	features, ok := buildinfo.NewFeatures(append([]buildinfo.Feature{buildinfo.AppIngressDomainPermitV1, buildinfo.AppIngressGatewayGrantV1, buildinfo.AppGatewayStepNodeV1}, names...)...)
	if !ok {
		t.Fatal("features")
	}
	return features
}

// The user's request is recorded in the plan; an entry that does not name
// app-replace-all cannot begin it (the old verdict stands), one that does can.
func TestReplaceAllRequestNeedsTheFeatureOnTheEntry(t *testing.T) {
	opts := AppPlanOptions{IngressDomainPermit: true, IngressGatewayGrant: true, GatewayStepNode: true, ReplaceAll: true}
	for _, entryHasFeature := range []bool{false, true} {
		f := func() *backupCoreFixture { f, _ := gatewayDiffFixtureOnly(t, true); return f }()
		q, err := replaceAllUpload(t, f, true, opts)
		if err != nil {
			t.Fatal(err)
		}
		op, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
		_ = op
		if entryHasFeature {
			command.Features = replaceAllFeatures(t, buildinfo.AppReplaceAllV1)
			applyDownCAS(t, f, command, state.Applied)
		} else {
			command.Features = replaceAllFeatures(t)
			applyDownCAS(t, f, command, state.Invalid)
		}
	}
}

// Asking for it on a cluster that does not have the feature is a plain
// refusal at plan time, with the same code the other unavailable features use.
func TestReplaceAllRequestOnAClusterWithoutTheFeatureIsRefused(t *testing.T) {
	f := func() *backupCoreFixture { f, _ := gatewayDiffFixtureOnly(t, true); return f }()
	_, err := replaceAllUpload(t, f, true, AppPlanOptions{IngressDomainPermit: true, IngressGatewayGrant: true, GatewayStepNode: true})
	var input *deployment.InputError
	if !errors.As(err, &input) || input.Code != "FEATURE_UNAVAILABLE" {
		t.Fatalf("want FEATURE_UNAVAILABLE, got %v", err)
	}
}

// Without the request nothing changes: no mark, begin-app as before.
func TestAppWithoutTheRequestBeginsAsBefore(t *testing.T) {
	f := func() *backupCoreFixture { f, _ := gatewayDiffFixtureOnly(t, true); return f }()
	q, err := replaceAllUpload(t, f, false, AppPlanOptions{IngressDomainPermit: true, IngressGatewayGrant: true, GatewayStepNode: true, ReplaceAll: true})
	if err != nil {
		t.Fatal(err)
	}
	_, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	command.Features = replaceAllFeatures(t, buildinfo.AppReplaceAllV1)
	applyDownCAS(t, f, command, state.Applied)
}
