// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Mixed voters: a deploy entry names state-refusal-codes only when every
// server has it, so a cluster with one older voter never writes a code and
// its receipts stay the bytes the older build writes.
func TestDeployEntriesNameRefusalCodesOnlyWithClusterFeature(t *testing.T) {
	p := Policy{}
	older, ok := buildinfo.NewFeatures(buildinfo.AppReplaceAllV1)
	if !ok {
		t.Fatal("features")
	}
	for _, action := range []string{"begin-app", "standalone-up"} {
		op := UserOperation{Change: Change{Action: action}}
		if got, err := p.CommandFeatures(op, state.State{}, older); err != nil || got.Has(buildinfo.StateRefusalCodesV1) {
			t.Fatal(action, "named it on a cluster without it", got, err)
		}
		if got, err := p.CommandFeatures(op, state.State{}, buildinfo.Own); err != nil || !got.Has(buildinfo.StateRefusalCodesV1) {
			t.Fatal(action, "did not name it", got, err)
		}
	}
	if buildinfo.Baseline(buildinfo.StateRefusalCodesV1) {
		t.Fatal("a receipt change must not be baseline")
	}
}
