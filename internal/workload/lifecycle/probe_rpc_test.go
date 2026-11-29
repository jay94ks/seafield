// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"testing"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func TestCheckerProbeCallIDIsStableAcrossPayloadChanges(t *testing.T) {
	request := probeRequest()
	original := ProbeCall{Schema: 1, Binding: requestDigest(request), Sequence: 1, Kind: "file", DeadlineUnixMilli: request.DeadlineUnixMilli, File: &contract.FileProbe{Service: "web", Path: "/ready", Kind: "regular"}}
	changed := original
	changed.DeadlineUnixMilli--
	changed.File = &contract.FileProbe{Service: "web", Path: "/changed", Kind: "regular"}
	if changed.ID() != original.ID() || changed.Digest() == original.Digest() {
		t.Fatal("changed payload created replacement native effect ID")
	}
	changed.Sequence++
	if changed.ID() == original.ID() {
		t.Fatal("probe sequence reused effect identity")
	}
}
