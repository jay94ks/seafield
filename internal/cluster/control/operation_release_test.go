// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func TestOperationReleaseCommandAndFeature(t *testing.T) {
	op := UserOperation{Schema: 1, Epoch: 1, RequestID: "own", Change: Change{Schema: 1, Action: "ingress-block"}}
	plain, err := EntryCommand(op)
	if err != nil || plain.Release != "" || !plain.Features.Empty() {
		t.Fatal("an operation without a release gained one", plain, err)
	}
	op.Release = []string{"a", "b"}
	c, err := EntryCommand(op)
	if err != nil || c.Release != "a\x00b" || !c.Features.Has(buildinfo.StateLedgerReleaseV1) {
		t.Fatal("release did not reach the entry with its feature", c, err)
	}
	if _, err := state.EncodeCommand(c); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]string{"own": {"own"}, "duplicate": {"a", "a"}, "empty": {""}, "nul": {"a\x00b"}, "long": {strings.Repeat("x", 257)}, "many": make([]string, state.MaxRelease+1)} {
		op.Release = bad
		if _, err := op.SignedCommand(); err == nil {
			t.Fatal("accepted a bad release list:", name)
		}
	}
}

// The largest part of an app upload still carries a full release list.
func TestLargestAppPartCarriesARelease(t *testing.T) {
	part, err := json.Marshal(AppUploadPart{Tenant: "tenant", ID: strings.Repeat("u", 128), Data: bytes.Repeat([]byte{255}, deployment.ArtifactPartBytes)})
	if err != nil {
		t.Fatal(err)
	}
	op := UserOperation{Schema: 1, Epoch: 1, RequestID: strings.Repeat("r", 128), Change: Change{Schema: 1, Action: "put-app-part", Payload: part}}
	for i := range state.MaxRelease {
		op.Release = append(op.Release, fmt.Sprintf("compose/%s/part-%03d", strings.Repeat("a", 64), i))
	}
	c, err := EntryCommand(op)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := state.EncodeCommand(c)
	if err != nil || len(raw) > state.MaxCommand {
		t.Fatal(len(raw), err)
	}
	if _, err := state.DecodeCommand(raw); err != nil {
		t.Fatal(err)
	}
	t.Log(len(raw), "of", state.MaxCommand)
}
