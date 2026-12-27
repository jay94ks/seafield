// SPDX-License-Identifier: Apache-2.0

package observability

import "testing"

// A server id may start with a digit: a cause naming such a peer is sent.
func TestCauseTakesAServerID(t *testing.T) {
	if !validPeer("96625ba449bf6094") || validPeer("9abc") {
		t.Fatal("server id rule")
	}
}
