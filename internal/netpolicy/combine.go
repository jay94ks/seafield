// SPDX-License-Identifier: Apache-2.0

package netpolicy

import "net/netip"

// Mode is how allowed lists of several levels join.
type Mode uint8

const (
	// Ordered (DNS): the cluster list, then what each lower level adds
	// after it; a duplicate keeps its first place (Jay 23:26 KST). A layer
	// with Replace drops what the levels above allowed.
	Ordered Mode = iota + 1
	// Union (egress): every level's allowed entries together (Jay 23:00).
	Union
)

// Layer is one level's record with where it came from, for Combine.
type Layer struct {
	From   Origin
	Record LevelRecord
	// Replace (Ordered only): a network that chose its own list
	// (Jay 23:29 KST). The denies of the levels above still apply.
	Replace bool
}

// Sourced is an entry of an effective list and the level it came from.
type Sourced struct {
	Entry Entry
	From  Origin
}

// Removed is an allowed entry a deny took out of the effective list.
type Removed struct {
	Entry    Entry
	From     Origin
	DeniedBy Origin
	Deny     Entry
}

// Denial is one deny entry and the level that set it.
type Denial struct {
	Entry Entry
	From  Origin
}

// DenySet is the deny entries of several levels together: a deny at any
// level wins (Jay 23:17 KST).
type DenySet []Denial

// Denies is the deny set of layers. Stored entries are canonical; one that
// does not parse is skipped.
func Denies(layers ...Layer) DenySet {
	var out DenySet
	for _, l := range layers {
		for _, s := range l.Record.Deny {
			if e, err := parseAny(s); err == nil {
				out = append(out, Denial{Entry: e, From: l.From})
			}
		}
	}
	return out
}

// Covering is the first deny that takes e out (Entry.Covers).
func (s DenySet) Covering(e Entry) (Denial, bool) {
	for _, d := range s {
		if d.Entry.Covers(e) {
			return d, true
		}
	}
	return Denial{}, false
}

// Match is the first deny that blocks address a (port 0 when there is
// none).
func (s DenySet) Match(a netip.AddrPort) (Denial, bool) {
	for _, d := range s {
		if d.Entry.MatchAddr(a) {
			return d, true
		}
	}
	return Denial{}, false
}

// MatchName is the first deny that blocks a resolved name.
func (s DenySet) MatchName(name string) (Denial, bool) {
	for _, d := range s {
		if d.Entry.MatchName(name) {
			return d, true
		}
	}
	return Denial{}, false
}

// Effective is the joined list of several levels.
type Effective struct {
	Entries []Sourced
	Removed []Removed
	// Deny is every level's deny entries; the enforcing side applies them
	// per address (resolved names, Server, ranges partly denied).
	Deny DenySet
}

// Combine joins layers ordered from the cluster down: allowed entries by
// mode, minus every layer's denies.
func Combine(mode Mode, layers ...Layer) Effective {
	var list []Sourced
	seen := map[Entry]bool{}
	for _, l := range layers {
		if mode == Ordered && l.Replace {
			list, seen = nil, map[Entry]bool{}
		}
		for _, s := range l.Record.Allow {
			e, err := parseAny(s)
			if err != nil || seen[e] {
				continue
			}
			seen[e] = true
			list = append(list, Sourced{Entry: e, From: l.From})
		}
	}
	eff := Effective{Deny: Denies(layers...)}
	for _, e := range list {
		if d, ok := eff.Deny.Covering(e.Entry); ok {
			eff.Removed = append(eff.Removed, Removed{Entry: e.Entry, From: e.From, DeniedBy: d.From, Deny: d.Entry})
			continue
		}
		eff.Entries = append(eff.Entries, e)
	}
	return eff
}

// ExpandServer puts a server's own resolvers where the effective list
// holds the Server entry, each checked against the denies; a resolver an
// earlier entry already lists keeps the earlier place. Without a Server
// entry (removed or denied) host is never used (Jay 23:27 KST).
func (eff Effective) ExpandServer(host []netip.AddrPort) Effective {
	out := Effective{Removed: eff.Removed, Deny: eff.Deny}
	seen := map[Entry]bool{}
	for _, e := range eff.Entries {
		if e.Entry.Kind != Server {
			seen[e.Entry] = true
		}
	}
	for _, e := range eff.Entries {
		if e.Entry.Kind != Server {
			out.Entries = append(out.Entries, e)
			continue
		}
		for _, u := range host {
			a := u.Addr().Unmap()
			r := Entry{Kind: AddrPort, Prefix: netip.PrefixFrom(a, a.BitLen()), Port: u.Port()}
			if seen[r] {
				continue
			}
			seen[r] = true
			if d, ok := eff.Deny.Match(r.AddrPort()); ok {
				out.Removed = append(out.Removed, Removed{Entry: r, From: e.From, DeniedBy: d.From, Deny: d.Entry})
				continue
			}
			out.Entries = append(out.Entries, Sourced{Entry: r, From: e.From})
		}
	}
	return out
}
