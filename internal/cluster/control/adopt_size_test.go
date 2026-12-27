// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// The export holds an item that goes into one Raft command to
// exportbundle.MaxCommandItem. This measures the command the client really
// sends for an item of that size: the signed operation with its session, the
// change and the payload, with the volume adoption's checks on top for the
// largest wrapper. The two constants must also be the same number.
func TestACommandItemAtTheExportLimitFitsOneRaftCommand(t *testing.T) {
	if exportbundle.MaxCommandValue != state.MaxValue {
		t.Fatalf("exportbundle.MaxCommandValue = %d, state.MaxValue = %d", exportbundle.MaxCommandValue, state.MaxValue)
	}
	var all []access.Action
	for _, a := range []access.Action{access.ManageCluster, access.ManageCredentials, access.NodeShell, access.Recover} {
		all = append(all, a)
	}
	session := access.Session{Schema: 1, ID: strings.Repeat("s", 64), User: strings.Repeat("u", 64), Credential: strings.Repeat("c", 64), Signature: make([]byte, 64),
		Scopes: []access.Scope{{Tenant: "*", Actions: all}}, Approval: &access.SessionApproval{Schema: 1, Signature: make([]byte, 64)}}
	size := func(wrap func(a exportbundle.Adoption) any, dataLen int) int {
		item := exportbundle.Item{Kind: "group", OldID: strings.Repeat("g", 128), OldRevision: 1 << 40, Data: []byte(`"` + strings.Repeat("a", dataLen) + `"`)}
		for i := 0; i < 5; i++ {
			var v [32]byte
			v[0] = byte(i + 1)
			item.Boxes = append(item.Boxes, exportbundle.Box{Voter: v})
		}
		a := exportbundle.Adoption{Kind: item.Kind, OldID: item.OldID, OldRevision: item.OldRevision, Digest: strings.Repeat("d", 64), BundleID: strings.Repeat("b", 64), Data: item.Data, Boxes: item.Boxes}
		raw, _ := json.Marshal(wrap(a))
		op := UserOperation{Schema: 1, Session: session, At: 1 << 40, Epoch: 1 << 20, RequestID: strings.Repeat("r", 64), RootRevision: 1 << 40, Signature: make([]byte, 64),
			Change: Change{Schema: 1, Action: AdoptVolumeAction, Principal: strings.Repeat("p", 64), Expected: 1 << 40, Payload: raw}}
		out, _ := json.Marshal(op)
		return len(out)
	}
	// Find the Data length whose adoption weighs exactly the limit.
	fit := func(wrap func(a exportbundle.Adoption) any) int {
		n := exportbundle.MaxCommandItem
		for n > 0 {
			item := exportbundle.Item{Kind: "group", OldID: strings.Repeat("g", 128), Data: []byte(`"` + strings.Repeat("a", n) + `"`)}
			for i := 0; i < 5; i++ {
				var v [32]byte
				v[0] = byte(i + 1)
				item.Boxes = append(item.Boxes, exportbundle.Box{Voter: v})
			}
			if exportbundle.AdoptFrameSize(item) <= exportbundle.MaxCommandItem {
				return n
			}
			n -= 256
		}
		return 0
	}
	plain := func(a exportbundle.Adoption) any { return a }
	volume := func(a exportbundle.Adoption) any {
		check := adopt.Check{Schema: 1, Kind: strings.Repeat("k", 32), Subject: strings.Repeat("s", 256), Verdict: strings.Repeat("v", 32), Reason: strings.Repeat("r", 512), Signature: make([]byte, 64)}
		stopped := check
		return VolumeAdopt{Adoption: a, Check: check, Stopped: &stopped}
	}
	for name, wrap := range map[string]func(exportbundle.Adoption) any{"plain adoption": plain, "volume adoption with two checks": volume} {
		if n := size(wrap, fit(plain)); n > state.MaxValue {
			t.Errorf("%s: an item at the export limit makes a %d-byte command, over state.MaxValue %d: raise exportbundle.CommandEnvelope", name, n, state.MaxValue)
		}
	}
}
