// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

var domainProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.Transitional(false), idna.VerifyDNSLength(true))

// NormalizeDomain returns the A-label form of a registrable domain name, or
// the canonical form of an IP address, or false. Wildcards, single labels,
// public suffixes (the golang.org/x/net/publicsuffix list, such as com or
// co.kr), zoned, unspecified and multicast addresses are refused. An IP
// entry covers that address only, so IP-SAN certificates can link (a LAN
// registry reached by its address).
func NormalizeDomain(name string) (string, bool) {
	name = strings.TrimSuffix(name, ".")
	if name == "" || len(name) > 253 || strings.ContainsAny(name, "*/ \t\r\n\x00") {
		return "", false
	}
	if a, err := netip.ParseAddr(name); err == nil {
		a = a.Unmap()
		if a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return "", false
		}
		return a.String(), true
	}
	ascii, err := domainProfile.ToASCII(name)
	if err != nil || ascii == "" || !strings.Contains(ascii, ".") {
		return "", false
	}
	ascii = strings.ToLower(ascii)
	if suffix, _ := publicsuffix.PublicSuffix(ascii); suffix == ascii {
		return "", false
	}
	return ascii, true
}

// DisplayDomain is the Unicode form of an A-label for people to read.
func DisplayDomain(name string) string {
	u, err := idna.ToUnicode(name)
	if err != nil {
		return name
	}
	return u
}

// DomainCovers reports whether host (a DNS name, possibly *.wildcard) lies
// inside the registered domain. An IP host is covered only by the same IP.
func DomainCovers(domain, host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return host == domain
	}
	if _, err := netip.ParseAddr(domain); err == nil {
		return false
	}
	host = strings.ToLower(strings.TrimPrefix(host, "*."))
	return host == domain || strings.HasSuffix(host, "."+domain)
}
