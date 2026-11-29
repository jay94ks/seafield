// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/sha256"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/servicecall"
)

func TestRQ9SelectorsPreserveOtherAuthenticatedFeatureBoundaries(t *testing.T) {
	call := servicecall.Request{App: "shop", Service: "api", Port: 8080, Path: "/", Method: "POST"}
	input := api.ServiceCallInput{Digest: sha256.Sum256(nil)}
	probe := deployment.GitProbeRequest{App: "shop", Repository: "https://git.example/repo.git", Branch: "main", Path: "app.yaml"}
	queries := []Request{
		typedRequest(t, api.StandaloneListMethod, api.StandaloneListQuery{Tenant: "tenant", After: "previous"}),
		typedRequest(t, api.StandaloneGetMethod, api.StandaloneGetQuery{Tenant: "tenant", Name: "debug"}),
	}
	foreign := []func(*Request){
		func(r *Request) { r.Params = json.RawMessage("{}") },
		func(r *Request) { r.Params = callRequest(call, input).Params },
		func(r *Request) { r.Params = probeRequest(probe).Params },
	}
	for _, q := range queries {
		t.Run(q.Method, func(t *testing.T) {
			if !q.validShape() || !q.validQuerySelectors() {
				t.Fatal("valid RQ9 request rejected")
			}
			for i, change := range foreign {
				bad := q
				change(&bad)
				if bad.validShape() {
					t.Fatal("mixed feature selector accepted", i)
				}
			}
		})
	}
	// tenant-storage shares the {Tenant, After} page shape, so only the method
	// name tells them apart; these methods take another shape.
	for _, method := range []string{"whoami", "ingresses", "service-call", "cd-probe"} {
		// A selector cannot turn another method into a standalone/file query.
		for _, q := range queries {
			q.Method = method
			if q.validShape() {
				t.Fatal("RQ9 selector crossed method", method)
			}
		}
	}
}
