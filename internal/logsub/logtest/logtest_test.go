// SPDX-License-Identifier: Apache-2.0

package logtest

import (
	"testing"

	"github.com/jay94ks/seafield/internal/logsub"
)

func TestRepeatedReasonLogsOnceAndAChangeLogsAgain(t *testing.T) {
	c := Start(t)
	c.OnlyOnChange("k: reason a", 5, 1, func() { logsub.Changed(logsub.Engine, "k", "reason a") })
	c.OnlyOnChange("k: reason b", 3, 1, func() { logsub.Changed(logsub.Engine, "k", "reason b") })
	c.Once("k: reason b")
	c.Never("reason c")
}
