// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

func TestOnlyAppsFailed(t *testing.T) {
	app := observability.Cause{Step: "managed", Tenant: "shop", App: "web"}
	u := func(causes ...observability.Cause) *observability.Unready {
		return &observability.Unready{Reason: "MODULE_PASS_FAILED", Steps: []string{"managed"}, Causes: causes}
	}
	full := make([]observability.Cause, observability.MaxCauses)
	for i := range full {
		full[i] = app
	}
	other := u(app)
	other.Steps = append(other.Steps, "node-disks")
	for name, c := range map[string]struct {
		u    *observability.Unready
		want bool
	}{
		"one app":            {u(app), true},
		"nothing said":       {u(), false},
		"server cause":       {u(app, observability.Cause{Step: "managed"}), false},
		"step with no cause": {other, false},
		"full list":          {u(full...), false},
		"peer wait":          {&observability.Unready{Reason: "PEER_WAIT", Causes: []observability.Cause{app}}, false},
		"no detail":          {nil, false},
	} {
		if onlyAppsFailed(c.u) != c.want {
			t.Error(name, !c.want)
		}
	}
}
