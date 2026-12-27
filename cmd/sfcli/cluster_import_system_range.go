// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// SystemRangeQuestions asks every node of b whether another bridge there uses
// a /24 that the node's system network member has or can be given, and fails
// when one does or a node cannot be asked. Its last line is "system range
// check: OK" or "system range check: FAILED (...)".
func (t importTarget) SystemRangeQuestions(ctx context.Context, out io.Writer, b exportbundle.Bundle) error {
	var nodes []string
	for _, it := range b.Items {
		if it.Kind == "nodes" {
			nodes = append(nodes, it.OldID)
		}
	}
	slices.Sort(nodes)
	taken, unasked := 0, 0
	for _, node := range nodes {
		used, err := t.send.SystemRange(ctx, api.AdoptCheckQuery{Node: node, SystemRange: true})
		if err != nil {
			unasked++
			fmt.Fprintf(out, "NOT ASKED %s: %v\n", node, err)
			continue
		}
		for _, u := range used {
			taken++
			fmt.Fprintf(out, "SYSTEM RANGE TAKEN on %s: %s\n", node, u)
		}
	}
	if taken > 0 || unasked > 0 {
		result := fmt.Sprintf("system range check: FAILED (%d system /24s used by another bridge, %d nodes not asked); remove those bridges or move their networks, then run the dry run again", taken, unasked)
		fmt.Fprintln(out, result)
		return errors.New(result)
	}
	fmt.Fprintln(out, "system range check: OK")
	return nil
}
