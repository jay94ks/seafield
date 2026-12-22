// SPDX-License-Identifier: Apache-2.0

package app

import "testing"

// A report is needed until the committed state holds this node's seal key, and
// again when the seal key changes.
func TestSealReportIsNeededUntilThePublishedKeyMatches(t *testing.T) {
	seal := [32]byte{9}
	if !sealReportNeeded([32]byte{}, seal, false) {
		t.Fatal("a node that published nothing needs to report")
	}
	if sealReportNeeded(seal, seal, true) {
		t.Fatal("a matching published key still needs a report")
	}
	if !sealReportNeeded(seal, [32]byte{10}, true) {
		t.Fatal("a changed seal key (re-key) needs a report")
	}
}
