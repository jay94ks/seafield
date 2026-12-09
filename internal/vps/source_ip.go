// SPDX-License-Identifier: Apache-2.0

package vps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// SourceIPReader is a provider that can say which address its API sees
// this server call from. A key whose allowed-IP list misses that address
// is refused (KindIPDenied), so the address is what the operator adds.
type SourceIPReader interface {
	SourceIP(ctx context.Context) (netip.Addr, error)
}

// SourceIP asks iwinv which address the request came from
// (GET /v1/test/ip, which needs no allowed IP). It is signed as every other
// call; only an IP address is taken from the answer.
func (p *iwinv) SourceIP(ctx context.Context) (netip.Addr, error) {
	const uri = "/v1/test/ip"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+uri, nil)
	if err != nil {
		return netip.Addr{}, &Error{Kind: KindInvalid}
	}
	if p.cred.Valid() && p.cred.SecretKey != "" {
		ts, sig := p.sign(uri)
		req.Header.Set("X-iwinv-Timestamp", ts)
		req.Header.Set("X-iwinv-Credential", p.cred.AccessKey)
		req.Header.Set("X-iwinv-Signature", sig)
	}
	req.Header.Set("Accept", "application/json")
	res, err := p.http.Do(req)
	if err != nil {
		return netip.Addr{}, &Error{Kind: KindTransport}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return netip.Addr{}, &Error{Kind: KindTransport}
	}
	if a, ok := findIP(raw); ok {
		return a, nil
	}
	return netip.Addr{}, &Error{Kind: KindProtocol}
}

// findIP takes the first IP address in a JSON answer (the envelope's
// result, a field of it, or the whole body as text).
func findIP(raw []byte) (netip.Addr, bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		a, err := netip.ParseAddr(strings.TrimSpace(string(raw)))
		return a.Unmap(), err == nil
	}
	if m, ok := v.(map[string]any); ok {
		if r, ok := m["result"]; ok {
			v = r
		}
	}
	var walk func(any, int) (netip.Addr, bool)
	walk = func(x any, depth int) (netip.Addr, bool) {
		switch t := x.(type) {
		case string:
			a, err := netip.ParseAddr(strings.TrimSpace(t))
			return a.Unmap(), err == nil
		case map[string]any:
			if depth > 2 {
				return netip.Addr{}, false
			}
			for _, k := range []string{"ip", "IP", "client_ip", "remote_ip", "addr", "address"} {
				if a, ok := walk(t[k], depth+1); ok {
					return a, true
				}
			}
		}
		return netip.Addr{}, false
	}
	return walk(v, 0)
}

// Describe is one line for a person about a failed provider call made from
// this server: the vendor's own code and what to do. For a refused source
// address it asks the vendor which address it saw (p a SourceIPReader),
// so the line names the address to allow. No key or response body is in
// it.
func Describe(ctx context.Context, vendor string, p any, err error) string {
	var e *Error
	code := ""
	if errors.As(err, &e) && e.Code != "" {
		code = " (" + e.Code + ")"
	}
	switch KindOf(err) {
	case KindIPDenied:
		s := vendor + " refused the call" + code + ": the key does not allow this server's address"
		if r, ok := p.(SourceIPReader); ok {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if a, err := r.SourceIP(ctx); err == nil {
				bits := 32
				if a.Is6() {
					bits = 128
				}
				return s + " " + a.String() + "; add " + netip.PrefixFrom(a, bits).String() + " to the key's allowed IPs (every voter calls the API)"
			}
		}
		return s + "; add this server's public address to the key's allowed IPs (every voter calls the API)"
	case KindAuth:
		return vendor + " refused the key" + code + "; check or rotate the account's key"
	case KindTransport:
		return vendor + " could not be reached" + code
	case "":
		return vendor + " call failed"
	}
	return vendor + " refused the call" + code
}

// Refused is a provider failure explained for a person: Class is the fixed
// failure code (PROVIDER_IP_DENIED, PROVIDER_AUTH, ...), Reason the line
// Describe made.
type Refused struct {
	Class, Reason string
	Err           error
}

func (r *Refused) Error() string { return r.Reason }
func (r *Refused) Unwrap() error { return r.Err }

// FailureCode is the fixed code shown for a failed provider read.
func FailureCode(err error) string {
	switch KindOf(err) {
	case KindAuth:
		return "PROVIDER_AUTH"
	case KindNotFound:
		return "INSTANCE_NOT_FOUND"
	case KindIPDenied:
		return "PROVIDER_IP_DENIED"
	case KindTransport:
		return "PROVIDER_UNREACHABLE"
	}
	return "PROVIDER_ERROR"
}
