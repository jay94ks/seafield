// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The token endpoint's refresh exchange: only a form POST with
// grant_type=refresh_token, the refresh, the next digest and this service;
// the exchange's answer carries only the access token; a refusal is
// invalid_grant with its typed reason, an outage temporarily_unavailable;
// without an exchange callback the grant is unsupported. A typed refusal
// at Basic carries its reason as the registry error code.
func TestRegistryRefreshExchange(t *testing.T) {
	spec, _, _ := serverFixture(t)
	var got RefreshRequest
	var answer error
	s := &Server{spec: spec, active: make(chan struct{}, spec.MaxRequests), server: &http.Server{ErrorLog: log.New(io.Discard, "", 0)}, auth: Authorization{
		Check: func(context.Context, string, Permission) error { return nil },
		Refresh: func(_ context.Context, q RefreshRequest) (RefreshResponse, error) {
			got = RefreshRequest{Refresh: append([]byte(nil), q.Refresh...), Next: q.Next, Service: q.Service, Source: q.Source}
			if answer != nil {
				return RefreshResponse{}, answer
			}
			return RefreshResponse{AccessToken: "eyJ.a.b", ExpiresIn: 3600, IssuedAt: "now"}, nil
		},
	}}
	post := func(form url.Values, contentType string) (int, map[string]any) {
		request := httptest.NewRequest("POST", "https://"+spec.Authority+"/token", strings.NewReader(form.Encode()))
		request.Host = spec.Authority
		request.Header.Set("Content-Type", contentType)
		response := httptest.NewRecorder()
		s.handle(response, request)
		var body map[string]any
		_ = json.Unmarshal(response.Body.Bytes(), &body)
		return response.Code, body
	}
	good := func() url.Values {
		return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"sfr_x"}, "sfc_new_refresh_sha256": {strings.Repeat("a", 64)}, "service": {spec.Authority}}
	}
	code, body := post(good(), "application/x-www-form-urlencoded")
	if code != 200 || body["access_token"] != "eyJ.a.b" || body["token_type"] != "Bearer" || body["refresh_token"] != nil || string(got.Refresh) != "sfr_x" || got.Next != strings.Repeat("a", 64) || got.Service != spec.Authority || got.Source == "" {
		t.Fatal("exchange", code, body, got.Next)
	}
	answer = Refused(ErrUnauthorized, "COMPAT_REFRESH_REUSED")
	if code, body = post(good(), "application/x-www-form-urlencoded"); code != 400 || body["error"] != "invalid_grant" || body["error_description"] != "COMPAT_REFRESH_REUSED" {
		t.Fatal("refusal", code, body)
	}
	answer = ErrUnavailable
	if code, body = post(good(), "application/x-www-form-urlencoded"); code != 503 || body["error"] != "temporarily_unavailable" {
		t.Fatal("outage", code, body)
	}
	answer = nil
	for name, form := range map[string]url.Values{
		"password grant": func() url.Values { v := good(); v.Set("grant_type", "password"); return v }(),
		"other service":  func() url.Values { v := good(); v.Set("service", "other"); return v }(),
		"no next":        func() url.Values { v := good(); v.Del("sfc_new_refresh_sha256"); return v }(),
		"extra field":    func() url.Values { v := good(); v.Set("refresh_token_2", "x"); return v }(),
		"repeated":       func() url.Values { v := good(); v.Add("refresh_token", "y"); return v }(),
	} {
		if code, body = post(form, "application/x-www-form-urlencoded"); code != 400 || body["access_token"] != nil {
			t.Fatal("accepted:", name, code, body)
		}
	}
	if code, _ = post(good(), "application/json"); code != 400 {
		t.Fatal("non-form body accepted")
	}
	s.auth.Refresh = nil
	if code, body = post(good(), "application/x-www-form-urlencoded"); code != 400 || body["error"] != "unsupported_grant_type" {
		t.Fatal("without exchange", code, body)
	}
	response := httptest.NewRecorder()
	s.deny(response, Permission{}, Refused(ErrUnauthorized, "COMPAT_REFRESH_NOT_ACCESS"))
	if response.Code != 401 || !strings.Contains(response.Body.String(), "COMPAT_REFRESH_NOT_ACCESS") || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("typed Basic refusal", response.Code, response.Body.String())
	}
}
