// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The digest prints as hex, not as 32 numbers, and the bytes stay out.
func TestDiagnosticsViewPrintsDigestAsHexAndNoBytes(t *testing.T) {
	b := control.NodeDiagnosticsBundle{Schema: 1, Node: "jay1", Truncated: true, Omitted: []string{"profile-heap"}, Data: []byte("bytes")}
	b.Digest[0], b.Digest[31] = 0xab, 0xcd
	raw, err := json.Marshal(diagnosticsView(b))
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if !strings.Contains(out, `"Digest":"ab`) || !strings.Contains(out, `cd"`) || strings.Contains(out, "Data") || !strings.Contains(out, `"Omitted":["profile-heap"]`) {
		t.Fatal(out)
	}
}
