// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestRegistryCatalogueRequestRequiresExactReadSelection(t *testing.T) {
	valid := api.RegistryCatalogQuery{Tenant: "tenant", Query: control.RegistryCatalogueQuery{Kind: "external", ID: "source", Repository: "team/app"}}
	if !valid.Valid() {
		t.Fatal("valid catalogue query")
	}
	for _, change := range []func(*api.RegistryCatalogQuery){
		func(q *api.RegistryCatalogQuery) { q.Tenant = "" }, func(q *api.RegistryCatalogQuery) { q.After = "invalid" },
		func(q *api.RegistryCatalogQuery) {
			q.Query = control.RegistryCatalogueQuery{Kind: "external", ID: "source", Repository: "../escape"}
		},
	} {
		copy := valid
		change(&copy)
		if copy.Valid() {
			t.Fatal("invalid catalogue fields", copy)
		}
	}
	if strict([]byte(`{"Tenant":"tenant","Query":{"Kind":"external","ID":"source"},"Node":"node-a"}`), &api.RegistryCatalogQuery{}) == nil {
		t.Fatal("foreign catalogue field accepted")
	}
}
