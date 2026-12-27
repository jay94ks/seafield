// SPDX-License-Identifier: Apache-2.0

package api

import "testing"

// A server id may start with a digit.
func TestSafeIDTakesAServerID(t *testing.T) {
	if !safeID("96625ba449bf6094") || safeID("9abc") {
		t.Fatal("server id rule")
	}
}
