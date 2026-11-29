// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"
)

func TestCDTogglePlanCannotMixSelectors(t *testing.T) {
	q := control.CDToggleQuery{App: "shop", Action: "pause-app-cd"}
	base := typedRequest(t, api.CDTogglePlanMethod, api.CDTogglePlanQuery{Tenant: "team", Toggle: q})
	if !base.validShape() || !base.validQuerySelectors() {
		t.Fatal("CD toggle query rejected")
	}
	for _, edit := range []func(*Request){func(r *Request) { r.Method = "whoami" }} {
		bad := base
		edit(&bad)
		if bad.validShape() {
			t.Fatal("mixed CD toggle selectors accepted")
		}
	}
	if (api.CDTogglePlanQuery{Toggle: q}).Valid() || (api.CDTogglePlanQuery{Tenant: "team"}).Valid() {
		t.Fatal("CD toggle without a tenant or a toggle accepted")
	}
}
