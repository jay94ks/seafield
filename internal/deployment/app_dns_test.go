// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"testing"
)

func TestAppDNSUpstreams(t *testing.T) {
	doc := func(app, service string) []byte {
		return []byte("services:\n  web:\n    image: docker.io/library/nginx@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n" + service + app)
	}
	c, err := ParseApp(doc("x-sfc: {dns: {upstreams: [1.1.1.1, \"[2606:4700:4700::1111]:5353\"], deny: [server, 8.8.0.0/16]}}\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ValidateApp(); err != nil {
		t.Fatal(err)
	}
	r := c.DNSUpstreams()
	if !slices.Equal(r.Allow, []string{"1.1.1.1:53", "[2606:4700:4700::1111]:5353"}) || len(r.Deny) != 2 {
		t.Fatal(r)
	}
	if c, err := ParseApp(doc("x-sfc: {dns: {}}\n", "")); err != nil || c.ValidateApp() != nil || len(c.DNSUpstreams().Allow) != 0 {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		doc("x-sfc: {dns: {upstreams: [dns.google]}}\n", ""),
		doc("x-sfc: {dns: {upstreams: [server]}}\n", ""),
		doc("x-sfc: {dns: {upstreams: [192.168.1.1]}}\n", ""),
		doc("x-sfc: {dns: {upstreams: [1.1.1.1, 1.1.1.1:53]}}\n", ""),
		doc("x-sfc: {dns: {upstreams: [1.1.1.1, 1.0.0.1, 9.9.9.9, 8.8.8.8, 8.8.4.4]}}\n", ""),
		doc("x-sfc: {dns: {servers: [1.1.1.1]}}\n", ""),
		doc("", "    x-sfc: {dns: {upstreams: [1.1.1.1]}}\n"),
	} {
		c, err := ParseApp(bad)
		if err == nil {
			err = c.ValidateApp()
		}
		if err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
