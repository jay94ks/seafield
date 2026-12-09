// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"os"
	"testing"
)

// The package's tests probe every interval; TestHealthRecheckAfterFailure
// sets the three-minute rule's wait itself.
func TestMain(m *testing.M) {
	healthRecheck = 0
	os.Exit(m.Run())
}
