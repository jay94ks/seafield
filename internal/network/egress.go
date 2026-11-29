// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"

	"github.com/jay94ks/seafield/internal/netpolicy"
)

// EgressMark marks a container's own connection that an egress allow list
// lets out of its managed bridge (any protocol and port). sfc_egress sets
// it, the isolation table lets a packet with exactly this mark leave a
// managed bridge, and sfc_egress masquerades it. The top bit is clear, so no
// route mark (routeMark sets it) can equal it. A container cannot set it:
// the mark is cleared when a packet leaves the container's namespace.
const EgressMark uint32 = 0x5fc0e9e5

// egressNonPublic are the private, shared, loopback, link-local, multicast
// and reserved IPv4 ranges (the cluster's own ranges are inside 10/8), from
// the one table internal/netpolicy keeps for both egress and DNS.
var egressNonPublic = netpolicy.NonPublicIPv4()

// EgressNonPublic returns the destinations that are not public addresses
// (a fresh copy). A cluster app sends requests to user-entered addresses
// (webhooks), so its automatic list denies these: it must not reach the
// LAN or other workspaces this way.
func EgressNonPublic() []netip.Prefix { return slices.Clone(egressNonPublic) }

// EgressPublic reports whether a is a public IPv4 address: outside
// EgressNonPublic.
func EgressPublic(a netip.Addr) bool {
	if !a.Is4() {
		return false
	}
	for _, p := range egressNonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// EgressSource is one container address on this server and where its new
// connections may go: a destination in Deny never, else one in Allow. A
// connection that was let out keeps going (its conntrack entry carries the
// mark) even after the lists change; a caller that narrows a list removes
// those entries itself.
type EgressSource struct {
	Source      netip.Addr
	Allow, Deny []netip.Prefix `json:",omitempty"`
	// Hosts are addresses an allowed domain resolved to, each open until
	// its record's time runs out. The kernel drops an element on its own
	// when that time passes, so a host stays open no longer than its
	// record even if sfcd stops.
	Hosts []EgressHost `json:",omitempty"`
}

// EgressHost is one address a domain entry resolved to and when it stops
// being open.
type EgressHost struct {
	Addr  netip.Addr
	Until time.Time
}

// egressHostTimeout is the shortest time an element is written with: a
// host closer to its end is left out instead.
const egressHostTimeout = time.Second

// egressTable is sfcd's own table; nothing else writes it.
const egressTable = "sfc_egress"

func normalizeEgress(sources []EgressSource, now time.Time) ([]EgressSource, error) {
	out := make([]EgressSource, 0, len(sources))
	for _, s := range sources {
		if !s.Source.Is4() || !packetAddress(s.Source) {
			return nil, ErrPolicy
		}
		n := EgressSource{Source: s.Source}
		var err error
		if n.Allow, err = egressPrefixes(s.Allow); err != nil {
			return nil, err
		}
		if n.Deny, err = egressPrefixes(s.Deny); err != nil {
			return nil, err
		}
		if n.Hosts, err = egressHosts(s.Hosts, now); err != nil {
			return nil, err
		}
		if len(n.Allow) == 0 && len(n.Hosts) == 0 {
			continue // nothing to let out
		}
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b EgressSource) int { return a.Source.Compare(b.Source) })
	for i := 1; i < len(out); i++ {
		if out[i].Source == out[i-1].Source {
			return nil, ErrPolicy
		}
	}
	return out, nil
}

// egressPrefixes: IPv4 prefixes, sorted, with every prefix inside another
// one dropped, so an interval set gets no overlapping ranges.
func egressPrefixes(in []netip.Prefix) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, p := range in {
		if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() {
			return nil, ErrPolicy
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	kept := out[:0]
	for _, p := range out {
		if n := len(kept); n > 0 && kept[n-1].Contains(p.Addr()) {
			continue // sorted: a later prefix that starts inside is inside
		}
		kept = append(kept, p)
	}
	return kept, nil
}

// egressHosts: IPv4 hosts sorted by address, one per address with the
// latest end, without those that end within egressHostTimeout. Until is
// cut to whole seconds so the same records give the same table.
func egressHosts(in []EgressHost, now time.Time) ([]EgressHost, error) {
	var out []EgressHost
	for _, h := range in {
		if !h.Addr.Is4() {
			return nil, ErrPolicy
		}
		h.Until = h.Until.Truncate(time.Second).UTC()
		if h.Until.Sub(now) < egressHostTimeout {
			continue
		}
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b EgressHost) int {
		if c := a.Addr.Compare(b.Addr); c != 0 {
			return c
		}
		return b.Until.Compare(a.Until)
	})
	return slices.CompactFunc(out, func(a, b EgressHost) bool { return a.Addr == b.Addr }), nil
}

func egressMarkBytes() []byte {
	raw := make([]byte, 4)
	binary.NativeEndian.PutUint32(raw, EgressMark)
	return raw
}

// egressMarked matches a packet carrying exactly the egress mark.
func egressMarked() []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyMARK, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: egressMarkBytes()}}
}

// egressElements are an interval set's elements for prefixes: a start key,
// and an end key one past the last address unless the range runs to the
// top of the address space.
func egressElements(prefixes []netip.Prefix) []nftables.SetElement {
	var out []nftables.SetElement
	for _, p := range prefixes {
		start := p.Addr().As4()
		out = append(out, nftables.SetElement{Key: start[:]})
		last := binary.BigEndian.Uint32(start[:]) | (uint32(1)<<(32-p.Bits()) - 1)
		if p.Bits() == 0 {
			last = ^uint32(0)
		}
		if last != ^uint32(0) {
			end := make([]byte, 4)
			binary.BigEndian.PutUint32(end, last+1)
			out = append(out, nftables.SetElement{Key: end, IntervalEnd: true})
		}
	}
	return out
}

// egressHostSet is a source's resolved hosts: a plain set whose elements
// each time out when their record does.
func egressHostSet(t *nftables.Table, name string, hosts []EgressHost, now time.Time) egressSet {
	set := &nftables.Set{Table: t, Name: name, KeyType: nftables.TypeIPAddr, HasTimeout: true}
	var elements []nftables.SetElement
	for _, h := range hosts {
		timeout := h.Until.Sub(now).Truncate(time.Millisecond)
		if timeout < egressHostTimeout {
			continue
		}
		key := h.Addr.As4()
		elements = append(elements, nftables.SetElement{Key: key[:], Timeout: timeout})
	}
	return egressSet{set: set, elements: elements}
}

type egressSet struct {
	set      *nftables.Set
	elements []nftables.SetElement
}

func egressTag(sources []EgressSource) []byte {
	raw, _ := json.Marshal(sources)
	h := sha256.Sum256(raw)
	return []byte("sfc-egress-1:" + hex.EncodeToString(h[:]))
}

func egressRules(sources []EgressSource, now time.Time) (*nftables.Table, []egressSet, []*nftables.Chain, map[string][]*nftables.Rule) {
	t := &nftables.Table{Name: egressTable, Family: nftables.TableFamilyIPv4}
	accept := nftables.ChainPolicyAccept
	// forward runs before the isolation table's forward chain (-10)
	forward := &nftables.Chain{Name: "forward", Table: t, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityMangle, Policy: &accept}
	post := &nftables.Chain{Name: "postrouting", Table: t, Type: nftables.ChainTypeNAT, Hooknum: nftables.ChainHookPostrouting, Priority: nftables.ChainPriorityNATSource, Policy: &accept}
	chains := []*nftables.Chain{forward, post}
	rules := map[string][]*nftables.Rule{}
	tag := egressTag(sources)
	add := func(c *nftables.Chain, e ...expr.Any) {
		rules[c.Name] = append(rules[c.Name], &nftables.Rule{Table: t, Chain: c, UserData: tag, Exprs: e})
	}
	mark := egressMarkBytes()
	// A connection that was let out: every later packet of it in the
	// original direction gets the mark again (the reply direction is the
	// isolation table's established reply).
	add(forward,
		&expr.Ct{Key: expr.CtKeyDIRECTION, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0}},
		&expr.Ct{Key: expr.CtKeyMARK, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: mark},
		&expr.Meta{Key: expr.MetaKeyMARK, Register: 1, SourceRegister: true},
		&expr.Verdict{Kind: expr.VerdictReturn})
	var sets []egressSet
	for i, s := range sources {
		source := s.Source.As4()
		from := []expr.Any{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 12, Len: 4},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: source[:]},
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 16, Len: 4},
		}
		allow := []expr.Any{
			&expr.Meta{Key: expr.MetaKeyMARK, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: make([]byte, 4)},
			&expr.Immediate{Register: 1, Data: mark},
			&expr.Ct{Key: expr.CtKeyMARK, Register: 1, SourceRegister: true},
			&expr.Meta{Key: expr.MetaKeyMARK, Register: 1, SourceRegister: true},
		}
		hosts := egressHostSet(t, "h"+strconv.Itoa(i), s.Hosts, now)
		for _, list := range []struct {
			set  egressSet
			then []expr.Any
		}{
			{egressSet{&nftables.Set{Table: t, Name: "d" + strconv.Itoa(i), KeyType: nftables.TypeIPAddr, Interval: true}, egressElements(s.Deny)}, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}},
			{egressSet{&nftables.Set{Table: t, Name: "a" + strconv.Itoa(i), KeyType: nftables.TypeIPAddr, Interval: true}, egressElements(s.Allow)}, allow},
			{hosts, allow},
		} {
			if len(list.set.elements) == 0 {
				continue
			}
			sets = append(sets, list.set)
			e := append(slices.Clone(from), &expr.Lookup{SourceRegister: 1, SetName: list.set.set.Name})
			add(forward, append(e, list.then...)...)
		}
	}
	add(post, append(egressMarked(), &expr.Masq{})...)
	return t, sets, chains, rules
}

// egressState reads sfcd's table: whether it is there and whether every
// one of its rules carries the tag of exactly these sources.
func egressState(c *nftables.Conn, sources []EgressSource, now time.Time) (present, same bool, err error) {
	tables, err := c.ListTablesOfFamily(nftables.TableFamilyIPv4)
	if err != nil {
		return false, false, err
	}
	var table *nftables.Table
	for _, t := range tables {
		if t.Name == egressTable {
			table = t
		}
	}
	if table == nil {
		return false, len(sources) == 0, nil
	}
	if len(sources) == 0 {
		return true, false, nil
	}
	_, _, want, wantRules := egressRules(sources, now)
	chains, err := c.ListChainsOfTableFamily(nftables.TableFamilyIPv4)
	if err != nil {
		return true, false, err
	}
	found := 0
	for _, got := range chains {
		if got.Table.Name != egressTable {
			continue
		}
		i := slices.IndexFunc(want, func(w *nftables.Chain) bool { return w.Name == got.Name })
		if i < 0 || got.Type != want[i].Type || got.Hooknum == nil || *got.Hooknum != *want[i].Hooknum || got.Priority == nil || *got.Priority != *want[i].Priority {
			return true, false, nil
		}
		rules, err := c.GetRules(table, got)
		if err != nil {
			return true, false, err
		}
		expected := wantRules[got.Name]
		if len(rules) != len(expected) {
			return true, false, nil
		}
		for j, r := range rules {
			if !bytes.Equal(r.UserData, expected[j].UserData) {
				return true, false, nil
			}
		}
		found++
	}
	return true, found == len(want), nil
}

// SetEgress makes this server let out exactly these container addresses,
// each to its own lists; no sources removes the table. The table is
// replaced in one nft batch. Only a managed bridge's own addresses can get
// out this way: the isolation table still drops a marked packet for another
// workspace's range before it lets the mark through.
func SetEgress(sources []EgressSource) error {
	now := time.Now()
	sources, err := normalizeEgress(sources, now)
	if err != nil {
		return err
	}
	c := &nftables.Conn{}
	present, same, err := egressState(c, sources, now)
	if err != nil || same {
		return err
	}
	t, sets, chains, rules := egressRules(sources, now)
	if present {
		c.DelTable(t)
	}
	if len(sources) != 0 {
		c.AddTable(t)
		for _, s := range sets {
			if err = c.AddSet(s.set, s.elements); err != nil {
				return err
			}
		}
		for _, ch := range chains {
			c.AddChain(ch)
		}
		for _, ch := range chains {
			for _, r := range rules[ch.Name] {
				c.AddRule(r)
			}
		}
	}
	if err = c.Flush(); err != nil {
		return err
	}
	if _, same, err = egressState(c, sources, now); err == nil && !same {
		err = ErrKernelOwnership
	}
	return err
}
