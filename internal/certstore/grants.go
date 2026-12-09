// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"net/netip"
	"strings"
)

// NormalizeRouteHost returns the canonical form of a route host: a domain
// name (A-label, lower case), optionally prefixed by "*.", or an IP address.
func NormalizeRouteHost(host string) (string, bool) {
	wild := strings.HasPrefix(host, "*.")
	n, ok := NormalizeDomain(strings.TrimPrefix(host, "*."))
	if !ok {
		return "", false
	}
	if wild {
		if _, err := netip.ParseAddr(n); err == nil {
			return "", false
		}
		return "*." + n, true
	}
	return n, true
}

// HostsOverlap reports whether one host pattern equals or lies under the
// other ("*.a.example" lies under "a.example").
func HostsOverlap(a, b string) bool {
	return HostWithin(a, b) || HostWithin(b, a)
}

// HostWithin reports whether host is outer or a name below it.
func HostWithin(host, outer string) bool {
	h, o := strings.TrimPrefix(host, "*."), strings.TrimPrefix(outer, "*.")
	if h == o {
		return !strings.HasPrefix(outer, "*.") || strings.HasPrefix(host, "*.")
	}
	return strings.HasSuffix(h, "."+o)
}
