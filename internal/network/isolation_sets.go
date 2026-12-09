// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// The isolation table keeps prefixes in named interval sets (lab B5
// 2026-12-07: one rule per Bridge and other tenant's prefix outgrew a netlink
// batch on jay4). The rules name sets, so their number follows the Bridges,
// TUNs and this server's tenants; a network joining or leaving elsewhere only
// changes set elements, and ApplyIsolation updates those elements in place.
//
//	all4/all6      every tenant's prefixes (IsolationSpec.Prefixes)
//	own4_N/own6_N  the prefixes of this server's N-th tenant (by name)
//	tun4_N/tun6_N  the N-th TUN's allowed prefixes (IsolationSpec.Tunnels)
//	net4_N/net6_N  the N-th Bridge's own network (IsolationBridge.Network)
type nftSet struct {
	set      *nftables.Set
	elements []nftables.SetElement
}

func isolationSetName(kind string, index int, v6 bool) string {
	family := "4"
	if v6 {
		family = "6"
	}
	if index < 0 {
		return kind + family
	}
	return kind + family + "_" + hex.EncodeToString([]byte{byte(index >> 8), byte(index)})
}

// isolationTenants are the tenants of this server's Bridges, sorted: the
// order own sets and host chains are numbered in.
func isolationTenants(s IsolationSpec) []string {
	var tenants []string
	for _, b := range s.Bridges {
		tenants = append(tenants, b.Tenant)
	}
	slices.Sort(tenants)
	return slices.Compact(tenants)
}

func isolationSets(s IsolationSpec, table *nftables.Table) []nftSet {
	var out []nftSet
	add := func(kind string, index int, prefixes []netip.Prefix) {
		for _, v6 := range []bool{false, true} {
			key := nftables.TypeIPAddr
			if v6 {
				key = nftables.TypeIP6Addr
			}
			var family []netip.Prefix
			for _, p := range prefixes {
				if p.Addr().Is6() == v6 {
					family = append(family, p)
				}
			}
			out = append(out, nftSet{set: &nftables.Set{Table: table, Name: isolationSetName(kind, index, v6), KeyType: key, Interval: true}, elements: intervalElements(family)})
		}
	}
	var all []netip.Prefix
	for _, p := range s.Prefixes {
		all = append(all, p.Prefix)
	}
	add("all", -1, all)
	for index, tenant := range isolationTenants(s) {
		var own []netip.Prefix
		for _, p := range s.Prefixes {
			if p.Tenant == tenant {
				own = append(own, p.Prefix)
			}
		}
		add("own", index, own)
	}
	for index, t := range s.Tunnels {
		add("tun", index, t.Prefixes)
	}
	for index, b := range s.Bridges {
		if len(b.Network) > 0 {
			add("net", index, b.Network)
		}
	}
	return out
}

// intervalElements are the prefixes as disjoint [first, end) ranges of one
// family: overlapping and adjacent prefixes merge, since an interval set
// takes no overlap. A range up to the family's last address has no end.
func intervalElements(prefixes []netip.Prefix) []nftables.SetElement {
	type span struct{ first, end netip.Addr } // end invalid: open
	var spans []span
	for _, p := range prefixes {
		p = p.Masked()
		last := lastAddress(p)
		spans = append(spans, span{p.Addr(), last.Next()})
	}
	slices.SortFunc(spans, func(a, b span) int { return a.first.Compare(b.first) })
	var merged []span
	for _, s := range spans {
		if n := len(merged); n > 0 && (!merged[n-1].end.IsValid() || s.first.Compare(merged[n-1].end) <= 0) {
			if merged[n-1].end.IsValid() && (!s.end.IsValid() || s.end.Compare(merged[n-1].end) > 0) {
				merged[n-1].end = s.end
			}
			continue
		}
		merged = append(merged, s)
	}
	var out []nftables.SetElement
	for _, s := range merged {
		out = append(out, nftables.SetElement{Key: s.first.AsSlice()})
		if s.end.IsValid() {
			out = append(out, nftables.SetElement{Key: s.end.AsSlice(), IntervalEnd: true})
		}
	}
	return out
}

func lastAddress(p netip.Prefix) netip.Addr {
	raw := p.Addr().AsSlice()
	for bit := p.Bits(); bit < len(raw)*8; bit++ {
		raw[bit/8] |= 0x80 >> (bit % 8)
	}
	a, _ := netip.AddrFromSlice(raw)
	return a
}

// familyAddress loads a packet's source or destination address of one
// family into register 1.
func familyAddress(v6, destination bool) []expr.Any {
	family, offset, length := byte(unix.NFPROTO_IPV4), uint32(12), uint32(4)
	if v6 {
		family, offset, length = unix.NFPROTO_IPV6, 8, 16
	}
	if destination {
		offset += length
	}
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{family}}, &expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: length}}
}

func setLookup(name string, invert bool) *expr.Lookup {
	return &expr.Lookup{SourceRegister: 1, SetName: name, Invert: invert}
}

// isolationShapeAlias marks every rule of the table: the spec without the
// prefixes the sets hold, so a prefix change leaves the rules as they are.
func isolationShapeAlias(s IsolationSpec) []byte {
	shape := s
	shape.Prefixes = nil
	shape.Tunnels = slices.Clone(s.Tunnels)
	for i := range shape.Tunnels {
		shape.Tunnels[i].Prefixes = nil
	}
	// A Bridge's network set is elements too; only whether it has one
	// shapes the rules. A spec without any keeps its earlier alias.
	shape.Bridges = slices.Clone(s.Bridges)
	for i := range shape.Bridges {
		if len(shape.Bridges[i].Network) > 0 {
			shape.Bridges[i].Network = []netip.Prefix{netip.PrefixFrom(netip.IPv4Unspecified(), 0)}
		}
	}
	raw, _ := json.Marshal(shape)
	hash := sha256.Sum256(raw)
	return []byte("sfc-isolation-2:" + hex.EncodeToString(hash[:]))
}

// legacyIsolationAlias is the mark the per-prefix table (before the sets)
// put on every rule: the whole spec's hash.
func legacyIsolationAlias(s IsolationSpec) []byte {
	raw, _ := json.Marshal(s)
	hash := sha256.Sum256(raw)
	return []byte("sfc-isolation-1:" + hex.EncodeToString(hash[:]))
}

func elementKey(e nftables.SetElement) string {
	flag := "s"
	if e.IntervalEnd {
		flag = "e"
	}
	return flag + hex.EncodeToString(e.Key)
}

func sameElements(a, b []nftables.SetElement) bool {
	x, y := make([]string, 0, len(a)), make([]string, 0, len(b))
	for _, e := range a {
		x = append(x, elementKey(e))
	}
	for _, e := range b {
		y = append(y, elementKey(e))
	}
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// elementDelta is what turns old into new: the elements to delete and add.
func elementDelta(old, new []nftables.SetElement) (remove, add []nftables.SetElement) {
	had, has := map[string]bool{}, map[string]bool{}
	for _, e := range old {
		had[elementKey(e)] = true
	}
	for _, e := range new {
		has[elementKey(e)] = true
	}
	for _, e := range old {
		if !has[elementKey(e)] {
			remove = append(remove, e)
		}
	}
	for _, e := range new {
		if !had[elementKey(e)] {
			add = append(add, e)
		}
	}
	return remove, add
}

// checkOwnedSets compares a table's sets and their elements with want's.
func checkOwnedSets(c *nftables.Conn, table *nftables.Table, want []nftSet) error {
	sets, err := nftRetry(func() ([]*nftables.Set, error) { return c.GetSets(table) })
	if err != nil {
		return err
	}
	if len(sets) != len(want) {
		return fmt.Errorf("%w: nft table %s: %d sets, want %d", ErrKernelOwnership, table.Name, len(sets), len(want))
	}
	for _, got := range sets {
		i := slices.IndexFunc(want, func(w nftSet) bool { return w.set.Name == got.Name })
		if i < 0 || got.KeyType.Name != want[i].set.KeyType.Name || got.Interval != want[i].set.Interval || got.IsMap || got.Anonymous {
			return fmt.Errorf("%w: nft table %s: set %s is foreign or differs", ErrKernelOwnership, table.Name, got.Name)
		}
		elements, err := nftRetry(func() ([]nftables.SetElement, error) { return c.GetSetElements(got) })
		if err != nil {
			return err
		}
		if !sameElements(elements, want[i].elements) {
			return fmt.Errorf("%w: nft table %s: set %s has %d elements that differ from the %d wanted", ErrKernelOwnership, table.Name, got.Name, len(elements), len(want[i].elements))
		}
	}
	return nil
}

// lookupLegacyIsolation finds owner's table in the per-prefix layout written
// for exactly s: no sets, and every rule carries s's legacy mark. sfcd wrote
// it before the sets; it is replaced on the next change (ApplyIsolation).
func lookupLegacyIsolation(s IsolationSpec) (*nftables.Conn, *nftables.Table, bool) {
	c := nftConn()
	tables, err := nftRetry(func() ([]*nftables.Table, error) { return c.ListTablesOfFamily(nftables.TableFamilyINet) })
	if err != nil {
		return nil, nil, false
	}
	var table *nftables.Table
	for _, t := range tables {
		if t.Name == isolationTable(s.Owner) {
			table = t
		}
	}
	if table == nil {
		return nil, nil, false
	}
	if sets, err := c.GetSets(table); err != nil || len(sets) != 0 {
		return nil, nil, false
	}
	chains, err := nftRetry(func() ([]*nftables.Chain, error) { return c.ListChains() })
	if err != nil {
		return nil, nil, false
	}
	alias := legacyIsolationAlias(s)
	rules := 0
	for _, chain := range chains {
		if chain.Table.Name != table.Name || chain.Table.Family != table.Family {
			continue
		}
		if !strings.HasPrefix(chain.Name, "input") && !strings.HasPrefix(chain.Name, "forward") && !slices.ContainsFunc([]string{"in_", "out_", "src_", "dst_", "gateway_", "host_"}, func(p string) bool { return strings.HasPrefix(chain.Name, p) }) {
			return nil, nil, false
		}
		got, err := nftRetry(func() ([]*nftables.Rule, error) { return c.GetRules(table, chain) })
		if err != nil {
			return nil, nil, false
		}
		for _, r := range got {
			if !bytes.Equal(r.UserData, alias) {
				return nil, nil, false
			}
			rules++
		}
	}
	if rules == 0 {
		return nil, nil, false
	}
	return c, table, true
}
