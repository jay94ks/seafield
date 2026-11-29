// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net"
	"net/netip"

	"github.com/jay94ks/seafield/internal/registry"
)

// managedRegistryAddress is where this server connects to a managed
// registry: the cluster knows its owner node, so no DNS lookup of the
// authority is needed (Jay 2026-11-28). A registry listening on one address
// is reached there; one listening on every address is reached on its owner's
// SFCP endpoint host, or on loopback when this server is the owner. "" when
// the owner's endpoint is not an IP (the caller then uses DNS as before).
func (r *Runtime) managedRegistryAddress(ctx context.Context, spec registry.Specification) string {
	listen, err := netip.ParseAddrPort(spec.Address)
	if err != nil {
		return ""
	}
	if !listen.Addr().IsUnspecified() {
		return listen.String()
	}
	if r.installation != nil && r.installation.record.Root.Self.ID == spec.Node {
		loopback := netip.MustParseAddr("127.0.0.1")
		if listen.Addr().Is6() {
			loopback = netip.IPv6Loopback()
		}
		return netip.AddrPortFrom(loopback, listen.Port()).String()
	}
	view, err := r.currentView(ctx)
	if err != nil {
		return ""
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return ""
	}
	entry, ok := members.Entry(spec.Node)
	if !ok {
		return ""
	}
	host, _, err := net.SplitHostPort(entry.CurrentPeer().Endpoint)
	if err != nil {
		return ""
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	return netip.AddrPortFrom(ip.Unmap(), listen.Port()).String()
}
