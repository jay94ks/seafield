// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

type rangeSender struct {
	adoptSender
	taken map[string][]string
}

func (s rangeSender) SystemRange(_ context.Context, q api.AdoptCheckQuery) ([]string, error) {
	if q.Node == "gone" {
		return nil, context.DeadlineExceeded
	}
	return s.taken[q.Node], nil
}

// The dry run stops with its own reason when another bridge on a node uses a
// /24 the system network would give it, or a node cannot be asked.
func TestImportDryRunChecksSystemRange(t *testing.T) {
	nodes := func(ids ...string) (b exportbundle.Bundle) {
		for _, id := range ids {
			b.Items = append(b.Items, exportbundle.Item{Kind: "nodes", OldID: id})
		}
		return b
	}
	send := rangeSender{taken: map[string][]string{"b": {"10.254.239.0/24 (bridge lab, 10.254.239.0/24)"}}}
	var out bytes.Buffer
	if err := (importTarget{send: send}).SystemRangeQuestions(context.Background(), &out, nodes("a")); err != nil || !strings.HasSuffix(out.String(), "system range check: OK\n") {
		t.Fatal(err, out.String())
	}
	out.Reset()
	err := (importTarget{send: send}).SystemRangeQuestions(context.Background(), &out, nodes("a", "b", "gone"))
	if err == nil || !strings.Contains(err.Error(), "1 system /24s used by another bridge, 1 nodes not asked") || !strings.Contains(out.String(), "SYSTEM RANGE TAKEN on b: 10.254.239.0/24") {
		t.Fatal(err, out.String())
	}
}
