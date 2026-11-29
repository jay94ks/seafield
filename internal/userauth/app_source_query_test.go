// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestAppSourceQueriesRejectCrossMethodSelectorsAndUnpinnedParts(t *testing.T) {
	q := control.AppSourceSelection{App: "app"}
	for _, r := range []Request{
		typedRequest(t, api.AppSourceMethod, api.AppSourceQuery{Tenant: "tenant", Selection: q}),
		typedRequest(t, api.AppRevisionsMethod, api.AppRevisionsQuery{Tenant: "tenant", Selection: q, After: "cursor"}),
	} {
		if !r.validShape() || !r.validQuerySelectors() {
			t.Fatal("valid app source query rejected", r.Method)
		}
	}
	local := control.AppSourceSelection{App: "app", Section: "local-services", Revision: 2, Part: 1, Digest: [32]byte{1}}
	if !(api.AppSourceQuery{Tenant: "tenant", Selection: local}).Valid() {
		t.Fatal("pinned local source section rejected")
	}
	for _, v := range []validator{
		api.AppSourceQuery{Selection: q},
		api.AppSourceQuery{Tenant: "tenant"},
		api.AppSourceQuery{Tenant: "tenant", Selection: control.AppSourceSelection{App: "app", Part: 1}},
		api.AppRevisionsQuery{Tenant: "tenant", Selection: control.AppSourceSelection{App: "app", Revision: 1}},
		api.AppRevisionsQuery{Tenant: "tenant", Selection: local},
		api.AppSourceQuery{Tenant: "tenant", Selection: control.AppSourceSelection{App: "app", Section: "local-services", Part: 1}},
	} {
		if v.Valid() {
			t.Fatalf("unpinned source selector accepted: %+v", v)
		}
	}
	// The source query is its own method: a node, a cursor or another
	// method's name does not carry it.
	base := typedRequest(t, api.AppSourceMethod, api.AppSourceQuery{Tenant: "tenant", Selection: q})
	for _, alter := range []func(*Request){func(r *Request) { r.Method = "whoami" }, func(r *Request) { r.Method = "submit" }} {
		r := base
		alter(&r)
		if r.validShape() {
			t.Fatal("foreign source selector accepted", r.Method)
		}
	}
}
