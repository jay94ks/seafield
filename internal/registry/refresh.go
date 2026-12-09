// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
)

// The token endpoint's OAuth2 POST grant_type=refresh_token exchanges a
// pair compat token's refresh for an access token (user account contract
// (1) "refresh 회전"; tech lead decision 2026-12-01). The client makes the
// next refresh itself and sends only its SHA-256 (sfc_new_refresh_sha256);
// the response carries only the access token, which docker login then
// takes as its password. The exchange itself is Authorization.Refresh,
// shared compat code outside this package.

// Refusal is an error with a typed reason the endpoint answers with.
type Refusal struct {
	Err    error
	Reason string
}

func (e *Refusal) Error() string { return e.Err.Error() + ": " + e.Reason }
func (e *Refusal) Unwrap() error { return e.Err }

// Refused wraps err (ErrUnauthorized or ErrForbidden) with a reason code.
func Refused(err error, reason string) error { return &Refusal{Err: err, Reason: reason} }

// RefreshRequest is one refresh exchange at this registry.
type RefreshRequest struct {
	Refresh []byte
	// Next is the lowercase hex SHA-256 of the refresh that replaces it.
	Next, Service, Source string
}

func (RefreshRequest) MarshalJSON() ([]byte, error) { return nil, ErrUnauthorized }
func (RefreshRequest) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted refresh exchange]")
}

// ExchangeRequest is one token exchange (RFC 8693 shape) at this registry:
// an outside issuer's JWT for the account named Username.
type ExchangeRequest struct {
	Subject                   []byte
	Username, Service, Source string
}

func (ExchangeRequest) MarshalJSON() ([]byte, error) { return nil, ErrUnauthorized }
func (ExchangeRequest) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted token exchange]")
}

const (
	GrantRefresh  = "refresh_token"
	GrantExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeJWT  = "urn:ietf:params:oauth:token-type:jwt"
	// TokenTypeAccess is what an exchange issues.
	TokenTypeAccess = "urn:ietf:params:oauth:token-type:access_token"
)

// RefreshResponse is the OAuth2 token response of an exchange.
type RefreshResponse struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type,omitempty"`
	TokenType       string `json:"token_type"`
	ExpiresIn       int64  `json:"expires_in"`
	IssuedAt        string `json:"issued_at"`
}

const maxRefreshForm = 4 << 10

func oauthError(w http.ResponseWriter, status int, code, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	body := map[string]string{"error": code}
	if reason != "" {
		body["error_description"] = reason
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRefreshForm))
	if err != nil {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	defer clear(raw)
	q, err := url.ParseQuery(string(raw))
	if err != nil || r.URL.RawQuery != "" {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	allowed := map[string][]string{
		GrantRefresh:  {"refresh_token", "sfc_new_refresh_sha256"},
		GrantExchange: {"subject_token", "subject_token_type", "username", "requested_token_type"},
	}
	fields, known := allowed[q.Get("grant_type")]
	if !known || q.Get("grant_type") == GrantRefresh && s.auth.Refresh == nil || q.Get("grant_type") == GrantExchange && s.auth.Exchange == nil {
		oauthError(w, 400, "unsupported_grant_type", "")
		return
	}
	for key, values := range q {
		if len(values) != 1 || key != "grant_type" && key != "service" && key != "client_id" && key != "scope" && !slices.Contains(fields, key) {
			oauthError(w, 400, "invalid_request", "")
			return
		}
	}
	if q.Get("grant_type") == GrantExchange {
		s.exchange(w, r, q)
		return
	}
	if q.Get("service") != s.spec.Authority || q.Get("refresh_token") == "" || len(q.Get("refresh_token")) > 256 || q.Get("sfc_new_refresh_sha256") == "" {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	source, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || source == "" {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	refresh := []byte(q.Get("refresh_token"))
	defer clear(refresh)
	response, err := s.auth.Refresh(r.Context(), RefreshRequest{Refresh: refresh, Next: q.Get("sfc_new_refresh_sha256"), Service: s.spec.Authority, Source: source})
	if err != nil {
		s.answerRefused(w, "refresh exchange", err)
		return
	}
	if response.AccessToken == "" || response.ExpiresIn < 1 {
		oauthError(w, 503, "temporarily_unavailable", "")
		return
	}
	s.issued(w, response, "")
}

func (s *Server) issued(w http.ResponseWriter, response RefreshResponse, issuedType string) {
	response.TokenType, response.IssuedTokenType = "Bearer", issuedType
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func (s *Server) answerRefused(w http.ResponseWriter, kind string, err error) {
	s.server.ErrorLog.Printf("registry %s rejected: error=%v", kind, err)
	var refusal *Refusal
	reason := ""
	if errors.As(err, &refusal) {
		reason = refusal.Reason
	}
	switch {
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrForbidden):
		oauthError(w, 400, "invalid_grant", reason)
	default:
		oauthError(w, 503, "temporarily_unavailable", reason)
	}
}

// exchange is grant_type token-exchange: subject_token an outside JWT
// (subject_token_type jwt) for the account username.
func (s *Server) exchange(w http.ResponseWriter, r *http.Request, q url.Values) {
	if q.Get("service") != s.spec.Authority || q.Get("subject_token_type") != TokenTypeJWT || q.Get("subject_token") == "" || len(q.Get("subject_token")) > 8<<10 ||
		q.Get("username") == "" || len(q.Get("username")) > 63 || q.Has("requested_token_type") && q.Get("requested_token_type") != TokenTypeAccess {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	source, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || source == "" {
		oauthError(w, 400, "invalid_request", "")
		return
	}
	subject := []byte(q.Get("subject_token"))
	defer clear(subject)
	response, err := s.auth.Exchange(r.Context(), ExchangeRequest{Subject: subject, Username: q.Get("username"), Service: s.spec.Authority, Source: source})
	if err != nil {
		s.answerRefused(w, "token exchange", err)
		return
	}
	if response.AccessToken == "" || response.ExpiresIn < 1 {
		oauthError(w, 503, "temporarily_unavailable", "")
		return
	}
	s.issued(w, response, TokenTypeAccess)
}
