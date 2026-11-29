// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func netPolicyDoc(app, service string) []byte {
	return []byte("services:\n  web:\n    image: docker.io/library/nginx@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n" + service + app)
}

func TestAppDNSAndEgressNormalized(t *testing.T) {
	c, err := ParseApp(netPolicyDoc("x-sfc:\n  dns: {upstreams: [1.1.1.1, \"8.8.8.8:5353\"], deny: [9.9.9.0/24]}\n  egress: [API.Example.com., 93.184.216.34, \"*.example.com\"]\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	if err = c.ValidateApp(); err != nil {
		t.Fatal(err)
	}
	if c.Sfc.DNS == nil || !slices.Equal(c.Sfc.DNS.Upstreams, []string{"1.1.1.1:53", "8.8.8.8:5353"}) || !slices.Equal(c.Sfc.DNS.Deny, []string{"9.9.9.0/24"}) {
		t.Fatalf("dns %+v", c.Sfc.DNS)
	}
	if !slices.Contains(c.Sfc.Egress, "api.example.com") || len(c.Sfc.Egress) != 3 {
		t.Fatal("egress", c.Sfc.Egress)
	}
	if r := c.EgressAllow(); !slices.Equal(r.Allow, c.Sfc.Egress) || r.Deny != nil {
		t.Fatal("egress record", r)
	}

	// An empty block or list is the same as no key.
	c, err = ParseApp(netPolicyDoc("x-sfc: {dns: {}, egress: []}\n", ""))
	if err != nil || c.Sfc.DNS != nil || c.Sfc.Egress != nil {
		t.Fatal("empty", err, c.Sfc.DNS, c.Sfc.Egress)
	}
}

func TestAppDNSAndEgressRefused(t *testing.T) {
	for _, tc := range []struct{ doc, path string }{
		{"x-sfc: {dns: {upstreams: [10.0.0.1]}}\n", "PRIVATE_ENTRY"},
		{"x-sfc: {dns: {upstreams: [dns.example.com]}}\n", "INVALID_ENTRY"},
		{"x-sfc: {dns: {upstreams: [1.1.1.1, 1.0.0.1, 8.8.8.8, 8.8.4.4, 9.9.9.9]}}\n", "ENTRY_LIMIT"},
		{"x-sfc: {dns: {servers: [1.1.1.1]}}\n", ""},
		{"x-sfc: {egress: [93.184.216.0/24]}\n", "INVALID_ENTRY"},
		{"x-sfc: {egress: [\"api.example.com:443\"]}\n", "INVALID_ENTRY"},
		{"x-sfc: {egress: [\"2001:db8::1\"]}\n", "INVALID_ENTRY"},
	} {
		c, err := ParseApp(netPolicyDoc(tc.doc, ""))
		if err == nil {
			err = c.ValidateApp()
		}
		var in *InputError
		if !errors.As(err, &in) || in.Code != "INVALID_FIELD" || !strings.Contains(in.Path, tc.path) {
			t.Errorf("%s: %v", tc.doc, err)
		}
	}
	// Per service: the blocks are app-wide.
	for _, svc := range []string{"    x-sfc: {dns: {upstreams: [1.1.1.1]}}\n", "    x-sfc: {egress: [93.184.216.34]}\n"} {
		c, err := ParseApp(netPolicyDoc("", svc))
		if err == nil {
			err = c.ValidateApp()
		}
		var in *InputError
		if !errors.As(err, &in) || in.Code != "INVALID_FIELD" {
			t.Errorf("%s: %v", svc, err)
		}
	}
}
