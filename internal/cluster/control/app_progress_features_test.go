// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
)

// An observe entry whose TaskFact names the container's image digest names
// no feature: app-task-image-digest is the 0.1.0 baseline.
func TestAppProgressImageDigestNamesNoFeature(t *testing.T) {
	report := AppProgress{Schema: 1, Reporter: [32]byte{1}, Tenant: "t", App: "a", Operation: "op", Key: "k", Action: "observe", Expected: 1, At: 10, Epoch: 1, RootRevision: 1,
		Observation: &deployment.Observation{Key: "k", TaskFact: &containerops.TaskFact{Name: "c", State: "running"}}}
	plain, err := report.Command()
	if err != nil || !plain.Features.Empty() {
		t.Fatalf("observation without a digest: features=%s err=%v", plain.Features, err)
	}
	report.Observation.TaskFact.ImageDigest = "registry.example/vt/tagt@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	with, err := report.Command()
	if err != nil || !with.Features.Empty() {
		t.Fatalf("observation with a digest: features=%s err=%v", with.Features, err)
	}
}
