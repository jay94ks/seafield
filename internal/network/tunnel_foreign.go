// SPDX-License-Identifier: Apache-2.0

package network

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const tunnelAliasPrefix = "sfc-tun-1:"

// describeRouteDevice names the device a conflicting route points at, so the
// error says which device holds it. A sfc TUN there is either another
// network's TUN of this cluster routing the same prefix, or one left from an
// earlier cluster on this server.
func describeRouteDevice(index int) string {
	link, err := netlink.LinkByIndex(index)
	if err != nil {
		return fmt.Sprintf("ifindex %d", index)
	}
	a := link.Attrs()
	if strings.HasPrefix(a.Alias, tunnelAliasPrefix) {
		return fmt.Sprintf("device %s (another sfc TUN on this server: either another network of this cluster routes the same prefix, or the device is left from an earlier cluster or an earlier identity of this server and ip link del %s removes it)", a.Name, a.Name)
	}
	if link.Type() == "bridge" && sfcBridgeName(a.Name) {
		return fmt.Sprintf("device %s (another sfc bridge on this server: either another network of this cluster has the same subnet, or the bridge is left from an earlier cluster or an earlier identity of this server and ip link del %s removes it)", a.Name, a.Name)
	}
	return fmt.Sprintf("device %s", a.Name)
}

// OwnDevices names the sfc TUN devices this journal's records name.
func (m *TunnelManager) OwnDevices() []string {
	own := m.ownDevices()
	out := make([]string, 0, len(own))
	for name := range own {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (m *TunnelManager) ownDevices() map[string]bool {
	own := map[string]bool{}
	for _, key := range m.journal.Keys() {
		r, err := m.journal.Read(key)
		if err != nil {
			continue
		}
		targets := []reconcile.Resource{r.State.Applied, r.State.Desired.Resource}
		if r.State.Pending != nil {
			targets = append(targets, r.State.Pending.Target)
		}
		for _, t := range targets {
			if !t.Present {
				continue
			}
			// By key and generation, not by decoding the spec: a record
			// this build cannot decode still owns its device (lab
			// 2026-12-07: jay4's TUN of a journal written by an earlier
			// layout was swept as foreign).
			if t.Generation != 0 {
				own[tunnelLinkName(m.driver.Owner, key, t.Generation)] = true
			}
		}
	}
	return own
}

// ForeignDevices lists the sfc TUN devices on this host that this journal's
// records do not name, with the routes they hold. After a re-init the old
// cluster's TUNs stay and can hold this cluster's routes. A retained owner
// from a key rotation also has its own TUNs, so callers only warn.
func (m *TunnelManager) ForeignDevices() ([]string, error) {
	own := m.ownDevices()
	links, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}
	var notes []string
	for _, link := range links {
		a := link.Attrs()
		if own[a.Name] || !strings.HasPrefix(a.Name, "mt") || !strings.HasPrefix(a.Alias, tunnelAliasPrefix) {
			continue
		}
		routes, _ := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{LinkIndex: a.Index}, netlink.RT_FILTER_OIF)
		notes = append(notes, fmt.Sprintf("%s [%s]", a.Name, strings.Join(routePrefixes(routes), " ")))
	}
	sort.Strings(notes)
	return notes, nil
}

// RemovedDevice is what a device held when it was removed.
type RemovedDevice struct {
	Name, Alias       string
	Addresses, Routes []string
}

func heldBy(link netlink.Link) (RemovedDevice, error) {
	a := link.Attrs()
	out := RemovedDevice{Name: a.Name, Alias: a.Alias}
	addresses, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return out, err
	}
	for _, x := range addresses {
		out.Addresses = append(out.Addresses, x.IPNet.String())
	}
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{LinkIndex: a.Index}, netlink.RT_FILTER_OIF)
	if err != nil {
		return out, err
	}
	out.Routes = routePrefixes(routes)
	return out, nil
}

func routePrefixes(routes []netlink.Route) []string {
	var out []string
	for _, r := range routes {
		if r.Dst == nil {
			continue
		}
		if p, ok := netip.AddrFromSlice(r.Dst.IP); ok {
			ones, _ := r.Dst.Mask.Size()
			out = append(out, netip.PrefixFrom(p.Unmap(), ones).String())
		}
	}
	sort.Strings(out)
	return out
}

// RemoveIdleForeignDevices deletes the sfc TUN (mt…, sfc-tun-1 alias) and
// sfc bridge (md + 12 hex) devices on this host that own does not name and
// that nothing uses: a TUN no process holds (no carrier) and a bridge with
// no port. Such a device was made by an earlier identity of this server (a
// node removed and joined again under a new key, lab 2026-12-01 jay1b) or by
// an earlier cluster, and its routes take this cluster's prefixes. A device
// something still uses is kept and returned in kept, with its routes.
//
// With tunOnly, bridges are left alone. record, when set, is told what a TUN
// holds before it is removed; its error keeps the device.
//
// own must name the devices of every owner this sfcd runs (the current key
// and the earlier keys it retains). It is called after the device list is
// read: a journal names a device before the device is made, so a device
// made meanwhile is named.
func RemoveIdleForeignDevices(own func() map[string]bool, tunOnly bool, record func(RemovedDevice) error) (removed, kept []string, err error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, nil, err
	}
	mine := own()
	ports := map[int]bool{}
	for _, link := range links {
		if master := link.Attrs().MasterIndex; master != 0 {
			ports[master] = true
		}
	}
	for _, link := range links {
		a := link.Attrs()
		tun := strings.HasPrefix(a.Name, "mt") && strings.HasPrefix(a.Alias, tunnelAliasPrefix)
		bridge := link.Type() == "bridge" && sfcBridgeName(a.Name)
		if mine[a.Name] || !tun && !bridge || tunOnly && !tun {
			continue
		}
		idle := tun && a.RawFlags&unix.IFF_LOWER_UP == 0 || bridge && !ports[a.Index]
		if !idle {
			routes, _ := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{LinkIndex: a.Index}, netlink.RT_FILTER_OIF)
			kept = append(kept, fmt.Sprintf("%s [%s]", a.Name, strings.Join(routePrefixes(routes), " ")))
			continue
		}
		if record != nil {
			held, err := heldBy(link)
			if err == nil {
				err = record(held)
			}
			if err != nil {
				return removed, kept, fmt.Errorf("record what %s holds before it is removed: %w", a.Name, err)
			}
		}
		if err := netlink.LinkDel(link); err != nil && !missingLink(err) {
			return removed, kept, fmt.Errorf("remove idle foreign device %s: %w", a.Name, err)
		}
		removed = append(removed, a.Name)
	}
	sort.Strings(removed)
	sort.Strings(kept)
	return removed, kept, nil
}
