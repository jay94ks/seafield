// SPDX-License-Identifier: Apache-2.0

//go:build linux

package clusterfixture

import "testing"

// A finished deploy that changes only one service leaves the others with the
// claim of the deploy before it. A stalled deploy after it that changes those
// is taken over by a corrected file.
func TestTakeoverAfterADeployThatLeftServicesAlone(t *testing.T) {
	p := startProd(t)
	p.must("shell-only", shape{Image: "a", ShellImage: "b"})
	p.stuck("stuck", shape{Image: "b", ShellImage: "b", Stuck: "rt-gateway"})
	p.must("fixed", shape{Image: "c", ShellImage: "b"})
}
