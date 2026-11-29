// SPDX-License-Identifier: Apache-2.0

package netpolicy

import (
	"net/netip"
	"slices"
	"strings"
)

// HostResolvers reads the nameserver lines of a resolv.conf on port 53,
// skipping loopback stubs (systemd-resolved's 127.0.0.53); callers pass the
// resolver's own upstream file when the stub is in use.
func HostResolvers(conf []byte) []netip.AddrPort {
	var out []netip.AddrPort
	for _, line := range strings.Split(string(conf), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		a, err := netip.ParseAddr(f[1])
		if err != nil || a.IsLoopback() || a.IsUnspecified() || a.Zone() != "" {
			continue
		}
		u := netip.AddrPortFrom(a.Unmap(), 53)
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// HostResolverFiles are the resolver configurations tried in order: the
// system file first, then systemd-resolved's list of real upstreams for
// when the system file only names its local stub (127.0.0.53).
var HostResolverFiles = []string{"/etc/resolv.conf", "/run/systemd/resolve/resolv.conf"}

// ReadHostResolvers is HostResolvers of the first file in HostResolverFiles
// that names a usable server; read is os.ReadFile outside tests.
func ReadHostResolvers(read func(string) ([]byte, error)) []netip.AddrPort {
	for _, path := range HostResolverFiles {
		if raw, err := read(path); err == nil {
			if out := HostResolvers(raw); len(out) != 0 {
				return out
			}
		}
	}
	return nil
}
