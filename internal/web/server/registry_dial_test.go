// SPDX-License-Identifier: Apache-2.0

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The registry client dials the owner's address for the authority (qa4:
// sfc-web could not reach reg.vt.lab.test), and other hosts as named.
func TestRegistryDialAt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	rt := dialAt(http.DefaultTransport, "reg.vt.lab.test:5443", u.Host)
	c := &http.Client{Transport: rt}
	res, err := c.Get("http://reg.vt.lab.test:5443/v2/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "reg.vt.lab.test:5443" {
		t.Fatalf("host: %q", body)
	}
	if _, err := c.Get("http://other.invalid:5443/v2/"); err == nil {
		t.Fatal("another host was sent to the registry's address")
	}
	if got := dialAt(rewriteTransport{"x"}, "a:1", u.Host); got != (rewriteTransport{"x"}) {
		t.Fatal("a test transport was replaced")
	}
	if authorityHostPort("reg.example") != "reg.example:443" || authorityHostPort("reg.example:5443") != "reg.example:5443" {
		t.Fatal("authorityHostPort")
	}
}
