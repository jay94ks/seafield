// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"strings"
	"testing"
)

// Without a terminal, recovery approve says plainly that -y does not
// skip its confirmation, before it reaches the node or opens a request.
func TestRecoveryApproveNeedsATerminal(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("recovery approve checks root first")
	}
	for _, args := range [][]string{{"recovery", "approve", "rctest"}, {"recovery", "approve", "rctest", "-y"}} {
		code, _, e := sfcli(t, args...)
		if code == 0 || !strings.Contains(e, "-y does not skip it") || strings.Contains(e, "Approvals:") {
			t.Fatal(args, code, e)
		}
	}
}
