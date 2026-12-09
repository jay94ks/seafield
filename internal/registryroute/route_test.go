// SPDX-License-Identifier: Apache-2.0

package registryroute

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func request(path string) *tree.Request {
	return &tree.Request{HTTP: &http.Request{URL: &url.URL{Path: path}}, Rest: path}
}

func TestForwardPicksLimitsAndOwner(t *testing.T) {
	r, ok := tree.Lookup(Kind)
	if !ok {
		t.Fatal("registry/forward:v1 not registered")
	}
	if _, _, err := r.Compile(json.RawMessage(`{"Registry":"images"}`), []tree.ChildRef{{ID: "x"}}, true); err == nil {
		t.Fatal("children accepted")
	}
	if _, _, err := r.Compile(json.RawMessage(`{"Registry":"images","Extra":1}`), nil, true); tree.CodeOf(err) != tree.CodeConfigUnknown {
		t.Fatal("unknown field with an exact tag", err)
	}
	if _, w, err := r.Compile(json.RawMessage(`{"Registry":"images","Extra":1}`), nil, false); err != nil || len(w) != 1 {
		t.Fatal("unknown field following latest", w, err)
	}
	if _, _, err := r.Compile(json.RawMessage(`{"Registry":"images","Limits":{"TimeoutMS":1,"IdleMS":10,"ResponseMS":1,"BodyBytes":1}}`), nil, true); err == nil {
		t.Fatal("limits outside the caps accepted")
	}
	h, _, err := r.Compile(json.RawMessage(`{"Tenant":"shop","Registry":"images"}`), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	SetResolver(func(tenant, id string) Backend {
		if tenant == "shop" && id == "images" {
			return Backend{Address: "10.254.240.3", Port: 5443, ServerName: "registry.shop.test", BlobBytes: 4 << 30}
		}
		return Backend{Code: CodeUnknown}
	})
	for path, timeout := range map[string]int64{"/v2/team/app/blobs/sha256:ab": 6 * 3600 * 1000, "/v2/team/app/blobs/uploads/u1": 6 * 3600 * 1000, "/v2/team/app/manifests/latest": 30000, "/token": 30000} {
		a, err := h.Handle(request(path))
		if err != nil {
			t.Fatal(path, err)
		}
		b := a.(tree.ToBackend)
		var l ingress.RouteLimits
		_ = json.Unmarshal(b.Limits, &l)
		if b.Address != "10.254.240.3" || b.Port != 5443 || b.TLS == nil || b.TLS.ServerName != "registry.shop.test" || l.TimeoutMS != timeout {
			t.Fatal(path, b, l)
		}
		if timeout != 30000 && l.BodyBytes != 4<<30 {
			t.Fatal("blob body is the registry's blob size", l)
		}
	}
	SetResolver(func(string, string) Backend { return Backend{Code: CodeStopped} })
	var nt *NoTarget
	if _, err := h.Handle(request("/v2/")); !errors.As(err, &nt) || nt.Code != CodeStopped {
		t.Fatal("stopped registry", err)
	}
}
