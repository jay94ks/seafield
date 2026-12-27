// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

type TenantPrefix struct {
	Tenant string
	Prefix netip.Prefix
}
type IsolationBridge struct {
	Tenant, Device string
	Prefixes       []netip.Prefix `json:",omitempty"`
	Managed        bool           `json:",omitempty"`
	// Network is everything of its tenant the Bridge's own network holds:
	// its pools here and the other members' pools its TUN reaches. Another
	// network of the same tenant is dropped like another tenant's, unless an
	// open virtual bridge or a route lets it through (virtual-bridge.md 1:
	// networks are apart without a bridge; lab B5 2026-12-07: a2↔a3 on one
	// server). Empty (a spec written before it) keeps the tenant-wide rule.
	Network []netip.Prefix `json:",omitempty"`
	// Sealed is a build's Bridge: of this server its containers reach only
	// the resolver port on their own gateway, not other ports or the
	// gateways of their tenant's other Bridges.
	Sealed bool `json:",omitempty"`
}
type IsolationTunnel struct {
	Tenant, Device string
	Prefixes       []netip.Prefix
}
type IsolationRoute struct {
	Device string
	Policy PacketRoutePolicy
}

// IsolationSpec is derived from committed source ownership and original native
// journals. It is not an app input, address allocator, or route admission grant.
type IsolationSpec struct {
	Schema   uint8
	Owner    string
	Prefixes []TenantPrefix
	Bridges  []IsolationBridge
	Routes   []IsolationRoute
	Tunnels  []IsolationTunnel `json:",omitempty"`
	Across   []IsolationAcross `json:",omitempty"`
}

func nativeDevice(name, prefix string) bool {
	return len(name) == 14 && strings.HasPrefix(name, prefix) && strings.Trim(name[2:], "0123456789abcdef") == ""
}

func NormalizeIsolation(s IsolationSpec) (IsolationSpec, error) {
	owner := strings.Split(s.Owner, "/")
	if s.Schema != 1 || len(owner) != 2 || len(s.Prefixes) > 4096 || len(s.Bridges) > 4096 || len(s.Routes) > 4096 || len(s.Tunnels) > 4096 {
		return s, ErrPolicy
	}
	for _, part := range owner {
		if decoded, err := hex.DecodeString(part); err != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != part || bytes.Equal(decoded, make([]byte, 32)) {
			return s, ErrPolicy
		}
	}
	s.Prefixes = slices.Clone(s.Prefixes)
	s.Bridges = slices.Clone(s.Bridges)
	s.Routes = slices.Clone(s.Routes)
	s.Tunnels = slices.Clone(s.Tunnels)
	slices.SortFunc(s.Prefixes, func(a, b TenantPrefix) int {
		if c := a.Prefix.Addr().Compare(b.Prefix.Addr()); c != 0 {
			return c
		}
		if a.Prefix.Bits() != b.Prefix.Bits() {
			return a.Prefix.Bits() - b.Prefix.Bits()
		}
		return strings.Compare(a.Tenant, b.Tenant)
	})
	s.Prefixes = slices.Compact(s.Prefixes)
	for i, p := range s.Prefixes {
		if p.Tenant == "" || len(p.Tenant) > 63 || strings.ContainsAny(p.Tenant, "/\x00") || !p.Prefix.IsValid() || p.Prefix != p.Prefix.Masked() || p.Prefix.Bits() == 0 || !packetAddress(p.Prefix.Addr()) {
			return s, ErrPolicy
		}
		for _, prior := range s.Prefixes[:i] {
			if p.Tenant != prior.Tenant && p.Prefix.Overlaps(prior.Prefix) {
				return s, fmt.Errorf("%w: %s of tenant %s overlaps %s of tenant %s", ErrPolicy, p.Prefix, p.Tenant, prior.Prefix, prior.Tenant)
			}
		}
	}
	slices.SortFunc(s.Bridges, func(a, b IsolationBridge) int { return strings.Compare(a.Device, b.Device) })
	for i := range s.Bridges {
		var err error
		s.Bridges[i].Prefixes, err = isolationPrefixes(s.Prefixes, s.Bridges[i].Tenant, s.Bridges[i].Prefixes)
		if err != nil || s.Bridges[i].Managed && len(s.Bridges[i].Prefixes) == 0 {
			return s, fmt.Errorf("%w: Bridge %s of tenant %s: prefixes %v are not its tenant's", ErrPolicy, s.Bridges[i].Device, s.Bridges[i].Tenant, s.Bridges[i].Prefixes)
		}
	}
	for i := range s.Bridges {
		b := &s.Bridges[i]
		if len(b.Network) > 4096 {
			return s, ErrPolicy
		}
		b.Network = slices.Clone(b.Network)
		slices.SortFunc(b.Network, func(x, y netip.Prefix) int { return strings.Compare(x.String(), y.String()) })
		b.Network = slices.Compact(b.Network)
		for _, prefix := range b.Network {
			if !prefix.IsValid() || prefix != prefix.Masked() || prefix.Bits() == 0 {
				return s, ErrPolicy
			}
		}
	}
	s.Bridges = slices.CompactFunc(s.Bridges, func(a, b IsolationBridge) bool {
		return a.Tenant == b.Tenant && a.Device == b.Device && a.Managed == b.Managed && a.Sealed == b.Sealed && slices.Equal(a.Prefixes, b.Prefixes) && slices.Equal(a.Network, b.Network)
	})
	for i, b := range s.Bridges {
		if b.Tenant == "" || !nativeDevice(b.Device, "md") || i > 0 && s.Bridges[i-1].Device == b.Device {
			return s, ErrPolicy
		}
		if !slices.ContainsFunc(s.Prefixes, func(p TenantPrefix) bool { return p.Tenant == b.Tenant }) {
			return s, ErrPolicy
		}
	}
	slices.SortFunc(s.Tunnels, func(a, b IsolationTunnel) int { return strings.Compare(a.Device, b.Device) })
	for i := range s.Tunnels {
		t := &s.Tunnels[i]
		var err error
		t.Prefixes, err = isolationPrefixes(s.Prefixes, t.Tenant, t.Prefixes)
		// A lone member's TUN has no routes: no prefix is allowed through it.
		if err != nil || t.Tenant == "" || !nativeDevice(t.Device, "mt") {
			return s, fmt.Errorf("%w: TUN %s of tenant %s: prefixes %v are not its tenant's", ErrPolicy, t.Device, t.Tenant, t.Prefixes)
		}
	}
	// A TUN device's name comes from its key and generation, not its route
	// set: while a route change is applied in place, its old and new route
	// sets name the same device. Both stay allowed until the change settles.
	merged := s.Tunnels[:0]
	for _, t := range s.Tunnels {
		if n := len(merged); n > 0 && merged[n-1].Device == t.Device && merged[n-1].Tenant == t.Tenant {
			union := append(slices.Clone(merged[n-1].Prefixes), t.Prefixes...)
			slices.SortFunc(union, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
			merged[n-1].Prefixes = slices.Compact(union)
			continue
		}
		merged = append(merged, t)
	}
	s.Tunnels = merged
	for i, t := range s.Tunnels {
		if i > 0 && s.Tunnels[i-1].Device == t.Device || slices.ContainsFunc(s.Routes, func(r IsolationRoute) bool { return r.Device == t.Device }) {
			return s, ErrPolicy
		}
	}
	for i := range s.Routes {
		r := &s.Routes[i]
		r.Policy.Ports = slices.Clone(r.Policy.Ports)
		remote := r.Policy.Source
		if r.Policy.LocalSource {
			remote = r.Policy.Destination
		}
		if !nativeDevice(r.Device, "mt") || !r.Policy.valid(TunnelSpec{Routes: []netip.Prefix{remote}}) || r.Policy.Bridge == "" {
			return s, ErrPolicy
		}
		var localTenant, sourceTenant, destinationTenant string
		for _, b := range s.Bridges {
			if b.Device == r.Policy.Bridge {
				localTenant = b.Tenant
			}
		}
		for _, p := range s.Prefixes {
			if p.Prefix == r.Policy.Source {
				sourceTenant = p.Tenant
			}
			if p.Prefix == r.Policy.Destination {
				destinationTenant = p.Tenant
			}
		}
		wanted := destinationTenant
		if r.Policy.LocalSource {
			wanted = sourceTenant
		}
		if localTenant == "" || sourceTenant == "" || destinationTenant == "" || sourceTenant == destinationTenant || wanted != localTenant {
			return s, ErrPolicy
		}
	}
	slices.SortFunc(s.Routes, func(a, b IsolationRoute) int {
		if c := strings.Compare(a.Device, b.Device); c != 0 {
			return c
		}
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return bytes.Compare(x, y)
	})
	for i := 1; i < len(s.Routes); i++ {
		if s.Routes[i-1].Device == s.Routes[i].Device {
			return s, ErrPolicy
		}
	}
	across, err := normalizeIsolationAcross(s)
	if err != nil {
		return s, err
	}
	s.Across = across
	return s, nil
}

func DecodeIsolation(raw string) (IsolationSpec, error) {
	var s IsolationSpec
	if len(raw) > 32<<20 || json.Unmarshal([]byte(raw), &s) != nil {
		return s, ErrPolicy
	}
	s, err := NormalizeIsolation(s)
	if err != nil {
		return s, err
	}
	canonical, _ := json.Marshal(s)
	if string(canonical) != raw {
		return s, ErrPolicy
	}
	return s, nil
}

// IsolationTableName is the nft table (inet family) that holds the tenant
// isolation of owner, for messages and logs.
func IsolationTableName(owner string) string { return isolationTable(owner) }

func isolationTable(owner string) string {
	h := sha256.Sum256([]byte("sfc-isolation-1\x00" + owner))
	return "sfc_i_" + hex.EncodeToString(h[:16])
}

func IsolationExists(owner string) (bool, error) {
	if _, err := NormalizeIsolation(IsolationSpec{Schema: 1, Owner: owner}); err != nil {
		return false, err
	}
	c := nftConn()
	tables, err := nftRetry(func() ([]*nftables.Table, error) { return c.ListTablesOfFamily(nftables.TableFamilyINet) })
	if err != nil {
		return false, err
	}
	for _, table := range tables {
		if table.Name == isolationTable(owner) {
			return true, nil
		}
	}
	return false, nil
}

// RemoveForeignIsolation deletes the inet sfc_i_ tables that belong to
// another owner: what a cluster this server was in before (a re-initialized
// cluster) left behind. Only sfcd writes sfc_ tables and a server runs one
// sfcd, so such a table has no owner left to remove it, and its forward and
// input chains would keep dropping traffic of bridges that no longer exist
// under the old names. It returns the names removed.
//
// retained are the owners this sfcd still runs besides owner: the earlier
// node keys whose original tasks stay (historical owners). Their tables are
// kept. Lab 2026-12-01: jay2 got a new node key, the new owner's first
// isolation removed the old key's table, and the old key's owner then failed
// its readback on every pass.
func RemoveForeignIsolation(owner string, retained ...string) ([]string, error) {
	keep := map[string]bool{}
	for _, o := range append([]string{owner}, retained...) {
		if _, err := NormalizeIsolation(IsolationSpec{Schema: 1, Owner: o}); err != nil {
			return nil, err
		}
		keep[isolationTable(o)] = true
	}
	c := nftConn()
	tables, err := nftRetry(func() ([]*nftables.Table, error) { return c.ListTablesOfFamily(nftables.TableFamilyINet) })
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, table := range tables {
		if strings.HasPrefix(table.Name, "sfc_i_") && !keep[table.Name] {
			c.DelTable(table)
			removed = append(removed, table.Name)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	if err = c.Flush(); err != nil {
		return nil, err
	}
	return removed, nil
}

func isolationRules(s IsolationSpec) tunnelFirewall {
	table := &nftables.Table{Name: isolationTable(s.Owner), Family: nftables.TableFamilyINet}
	f := tunnelFirewall{table: table, rules: map[string][]*nftables.Rule{}, sets: isolationSets(s, table)}
	alias := isolationShapeAlias(s)
	tenants := isolationTenants(s)
	tenantIndex := func(tenant string) int { return slices.Index(tenants, tenant) }
	// foreign matches an address of another tenant than the one with own
	// set index: in every tenant's set, not in its own.
	foreign := func(own int, v6, destination bool, verdict expr.Any) []expr.Any {
		return append(familyAddress(v6, destination), setLookup(isolationSetName("all", -1, v6), false), setLookup(isolationSetName("own", own, v6), true), verdict)
	}
	accept := nftables.ChainPolicyAccept
	priority := nftables.ChainPriority(-10)
	input := &nftables.Chain{Name: "input", Table: table, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookInput, Priority: &priority, Policy: &accept}
	forward := &nftables.Chain{Name: "forward", Table: table, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookForward, Priority: &priority, Policy: &accept}
	f.chains = append(f.chains, input, forward)
	add := func(chain *nftables.Chain, expressions ...expr.Any) {
		f.rules[chain.Name] = append(f.rules[chain.Name], &nftables.Rule{Table: table, Chain: chain, Exprs: expressions, UserData: alias})
	}
	iface := func(key expr.MetaKey, device string) []expr.Any {
		name := make([]byte, 16)
		copy(name, device)
		return []expr.Any{&expr.Meta{Key: key, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: name}}
	}
	prefixMatch := func(prefix netip.Prefix, destination bool) []expr.Any {
		family, offset, length := byte(unix.NFPROTO_IPV6), uint32(8), uint32(16)
		if prefix.Addr().Is4() {
			family, offset, length = unix.NFPROTO_IPV4, 12, 4
		}
		if destination {
			offset += length
		}
		return []expr.Any{&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{family}}, &expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: length}, &expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: length, Mask: prefixNet(prefix).Mask, Xor: make([]byte, length)}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: prefix.Addr().AsSlice()}}
	}
	for index, b := range s.Bridges {
		if b.Managed {
			for _, expressions := range isolationNeighborRules(b, iface, prefixMatch) {
				add(input, expressions...)
				rule := append(iface(expr.MetaKeyOIFNAME, b.Device), expressions...)
				add(forward, rule...)
			}
			for _, expressions := range isolationLocalInputRules(s, b, iface, prefixMatch) {
				add(input, expressions...)
			}
		}
		for _, out := range []bool{true, false} {
			name := "in_"
			meta, otherMeta := expr.MetaKeyOIFNAME, expr.MetaKeyIIFNAME
			if out {
				name = "out_"
				meta, otherMeta = expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME
			}
			chain := &nftables.Chain{Name: fmtIsolationChain(name, index), Table: table}
			f.chains = append(f.chains, chain)
			jump := append(iface(meta, b.Device), &expr.Verdict{Kind: expr.VerdictJump, Chain: chain.Name})
			add(forward, jump...)
			if out {
				add(input, jump...)
			}
			if b.Managed {
				addressName := "dst_"
				if out {
					addressName = "src_"
				}
				address := &nftables.Chain{Name: fmtIsolationChain(addressName, index), Table: table}
				f.chains = append(f.chains, address)
				for _, prefix := range b.Prefixes {
					add(address, append(prefixMatch(prefix, !out), &expr.Verdict{Kind: expr.VerdictReturn})...)
				}
				add(address, &expr.Verdict{Kind: expr.VerdictDrop})
				add(chain, &expr.Verdict{Kind: expr.VerdictJump, Chain: address.Name})
			}
			for _, route := range s.Routes {
				if route.Policy.Bridge != b.Device {
					continue
				}
				for _, match := range routePacketRules(route.Policy, out) {
					rule := append(iface(otherMeta, route.Device), match...)
					add(chain, rule...)
				}
			}
			// An open virtual bridge's exceptions come before the other
			// tenants' prefixes are dropped (virtual-bridge.md 6 nft).
			for _, across := range s.Across {
				if across.Bridge == b.Device {
					for _, rule := range isolationAcrossRules(across, out, iface, prefixMatch) {
						add(chain, rule...)
					}
				}
			}
			// Its tenant's other networks go the same way as other tenants.
			if len(b.Network) > 0 {
				for _, v6 := range []bool{false, true} {
					rule := append(familyAddress(v6, out), setLookup(isolationSetName("own", tenantIndex(b.Tenant), v6), false), setLookup(isolationSetName("net", index, v6), true), &expr.Verdict{Kind: expr.VerdictDrop})
					add(chain, rule...)
				}
			}
			for _, v6 := range []bool{false, true} {
				add(chain, foreign(tenantIndex(b.Tenant), v6, out, &expr.Verdict{Kind: expr.VerdictDrop})...)
			}
			if b.Managed {
				for _, rule := range isolationManagedTraffic(s, b, out, iface, prefixMatch) {
					add(chain, rule...)
				}
			} else {
				add(chain, &expr.Verdict{Kind: expr.VerdictReturn})
			}
		}
	}
	for index, b := range s.Bridges {
		if !b.Managed {
			continue
		}
		chain := &nftables.Chain{Name: fmtIsolationChain("gateway_", index), Table: table}
		f.chains = append(f.chains, chain)
		for _, prefix := range b.Prefixes {
			add(input, append(prefixMatch(prefix, true), &expr.Verdict{Kind: expr.VerdictJump, Chain: chain.Name})...)
		}
		for _, rule := range isolationManagedTraffic(s, b, false, iface, prefixMatch) {
			add(chain, rule...)
		}
	}
	// Local gateway/DNS addresses take INPUT rather than FORWARD. Aggregate
	// by tenant so multiple local Bridges cannot veto each other's exact TUN
	// exception, while a foreign source on an ordinary TUN is still denied.
	for index, tenant := range tenants {
		chain := &nftables.Chain{Name: fmtIsolationChain("host_", index), Table: table}
		f.chains = append(f.chains, chain)
		for _, v6 := range []bool{false, true} {
			add(input, append(familyAddress(v6, true), setLookup(isolationSetName("own", index, v6), false), &expr.Verdict{Kind: expr.VerdictJump, Chain: chain.Name})...)
		}
		for _, route := range s.Routes {
			local := false
			for _, b := range s.Bridges {
				local = local || b.Tenant == tenant && b.Device == route.Policy.Bridge
			}
			if !local {
				continue
			}
			for _, match := range routePacketRules(route.Policy, false) {
				add(chain, append(iface(expr.MetaKeyIIFNAME, route.Device), match...)...)
			}
		}
		for _, v6 := range []bool{false, true} {
			add(chain, foreign(index, v6, false, &expr.Verdict{Kind: expr.VerdictDrop})...)
		}
		add(chain, &expr.Verdict{Kind: expr.VerdictReturn})
	}
	// Owner marker also makes an otherwise empty definition distinguishable
	// from a foreign table at the same name.
	add(input, &expr.Verdict{Kind: expr.VerdictReturn})
	add(forward, &expr.Verdict{Kind: expr.VerdictReturn})
	return f
}

func fmtIsolationChain(prefix string, index int) string {
	return prefix + hex.EncodeToString([]byte{byte(index >> 8), byte(index)})
}

// InspectIsolation only reads this exact owner's table; it neither repairs an
// absent table nor treats a foreign definition as an applied policy. A table
// sfcd wrote for exactly s in the per-prefix layout (before the sets) counts
// as present: it enforces the same spec, and the next change replaces it.
func InspectIsolation(s IsolationSpec) (bool, error) {
	if err := canonicalIsolation(s); err != nil {
		return false, err
	}
	_, table, _, err := lookupIsolation(s)
	return table != nil, err
}

// lookupIsolation finds owner's table as written for s: in the set layout,
// or (legacy true) in the per-prefix one.
func lookupIsolation(s IsolationSpec) (*nftables.Conn, *nftables.Table, bool, error) {
	c, table, err := lookupOwnedFirewall(isolationRules(s))
	if err == nil {
		return c, table, false, nil
	}
	if lc, lt, ok := lookupLegacyIsolation(s); ok {
		return lc, lt, true, nil
	}
	return nil, nil, false, err
}

// ApplyIsolation atomically replaces only the exact original/target table.
// create is false for recovery of an already dispatched operation. When
// only prefixes changed (the same Bridges, TUNs and exceptions), it adds and
// deletes set elements in one batch and keeps the rules; otherwise it
// replaces the table in one batch.
func ApplyIsolation(ctx context.Context, previous *IsolationSpec, target IsolationSpec, create bool) error {
	if err := canonicalIsolation(target); err != nil {
		return err
	}
	if previous != nil {
		if err := canonicalIsolation(*previous); err != nil {
			return err
		}
		if previous.Owner != target.Owner {
			return fmt.Errorf("%w: isolation owner %s, previous %s", ErrKernelOwnership, target.Owner, previous.Owner)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	want := isolationRules(target)
	c, table, legacy, err := lookupIsolation(target)
	if err == nil && table != nil && !legacy {
		return nil
	}
	if err != nil {
		if previous == nil {
			return err
		}
		c, table, legacy, err = lookupIsolation(*previous)
		if err != nil {
			return err
		}
		if table != nil && !legacy && bytes.Equal(isolationShapeAlias(*previous), isolationShapeAlias(target)) {
			return applyIsolationSets(c, isolationRules(*previous), want, target)
		}
	}
	if table == nil && (!create || previous != nil) {
		return fmt.Errorf("%w: isolation table of %s is missing (create %v, previous %v)", ErrKernelOwnership, target.Owner, create, previous != nil)
	}
	return replaceIsolation(c, table, want, target)
}

// replaceIsolation deletes table (if any) and makes want, in one batch: one
// kernel transaction, so no packet sees the chains empty.
func replaceIsolation(c *nftables.Conn, table *nftables.Table, want tunnelFirewall, target IsolationSpec) error {
	if table != nil {
		c.DelTable(table)
	}
	c.AddTable(want.table)
	for _, set := range want.sets {
		if err := c.AddSet(set.set, set.elements); err != nil {
			return err
		}
	}
	for _, chain := range want.chains {
		c.AddChain(chain)
	}
	// Jump targets must exist when the kernel processes each rule, even
	// within one atomic batch. Base chains can reference later child chains.
	for _, chain := range want.chains {
		for _, rule := range want.rules[chain.Name] {
			c.AddRule(rule)
		}
	}
	if err := flushNFT(c); err != nil {
		return err
	}
	return readbackIsolation(target)
}

// UpgradeIsolation replaces owner's table written for applied in the
// per-prefix layout (before the sets) by the set layout, in one transaction,
// on the first pass after an upgrade. It reports whether it replaced one; a
// table already in the set layout, or none, is left as it is.
func UpgradeIsolation(ctx context.Context, applied IsolationSpec) (bool, error) {
	if err := canonicalIsolation(applied); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, _, err := lookupOwnedFirewall(isolationRules(applied)); err == nil {
		return false, nil
	}
	c, table, ok := lookupLegacyIsolation(applied)
	if !ok {
		return false, nil
	}
	return true, replaceIsolation(c, table, isolationRules(applied), applied)
}

// applyIsolationSets moves the set elements from old to want in one batch
// (one kernel transaction): the rules stay.
func applyIsolationSets(c *nftables.Conn, old, want tunnelFirewall, target IsolationSpec) error {
	changed := false
	for i, set := range want.sets {
		remove, add := elementDelta(old.sets[i].elements, set.elements)
		if len(remove) != 0 {
			if err := c.SetDeleteElements(set.set, remove); err != nil {
				return err
			}
			changed = true
		}
		if len(add) != 0 {
			if err := c.SetAddElements(set.set, add); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		if err := flushNFT(c); err != nil {
			return err
		}
	}
	return readbackIsolation(target)
}

func readbackIsolation(target IsolationSpec) error {
	present, err := InspectIsolation(target)
	if !present {
		return errors.Join(err, ErrKernelOwnership)
	}
	return err
}

func RemoveIsolation(ctx context.Context, original IsolationSpec) error {
	if err := canonicalIsolation(original); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c, table, _, err := lookupIsolation(original)
	if err != nil || table == nil {
		return err
	}
	c.DelTable(table)
	if err := flushNFT(c); err != nil {
		return err
	}
	present, err := InspectIsolation(original)
	if present {
		return errors.Join(err, ErrKernelOwnership)
	}
	return err
}

func canonicalIsolation(s IsolationSpec) error {
	normalized, err := NormalizeIsolation(s)
	if err != nil {
		return err
	}
	a, _ := json.Marshal(s)
	b, _ := json.Marshal(normalized)
	if !bytes.Equal(a, b) {
		return ErrPolicy
	}
	return nil
}
