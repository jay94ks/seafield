// SPDX-License-Identifier: Apache-2.0

package compat

import (
	"testing"

	"github.com/jay94ks/seafield/tests/clusterfixture"
)

// TestMain runs the package in a network namespace of its own when root
// (clusterfixture.Main), so what its clusters' nodes leave in the kernel
// (TUN devices, bridges, routes) never meets another package or the host.
func TestMain(m *testing.M) { clusterfixture.Main(m) }
