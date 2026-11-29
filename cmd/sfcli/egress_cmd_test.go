// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/jay94ks/seafield/internal/netpolicy"
)

func TestEgressScopeFlags(t *testing.T) {
	for _, c := range []struct {
		tenant, app string
		cluster     bool
		want        netpolicy.Scope
		bad         bool
	}{
		{want: netpolicy.Scope{}},
		{tenant: "shop", want: netpolicy.Scope{Tenant: "shop"}},
		{app: "web", want: netpolicy.Scope{App: "web"}},
		{app: "sfc-web", want: netpolicy.Scope{App: "web"}},
		{app: "web", tenant: "shop", bad: true},
		{app: "web", cluster: true, bad: true},
		{tenant: "shop", cluster: true, bad: true},
	} {
		f := egressScopeFlags{g: &globals{tenant: c.tenant}, cluster: c.cluster, clusterApp: c.app}
		got, err := f.scope()
		if (err != nil) != c.bad || !c.bad && got != c.want {
			t.Error(c, got, err)
		}
		if !c.bad && c.app != "" && egressLevel(got) != netpolicy.App {
			t.Error("a cluster app list is an app list", c)
		}
	}
}
