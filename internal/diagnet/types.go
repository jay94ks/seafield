// SPDX-License-Identifier: Apache-2.0

// Package diagnet reads a server's network state for the diagnostics
// inspect topic net (devel/design/diagnostics.md C4) through netlink and
// /proc/sys, without running a tool. It only reads.
package diagnet

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Namespace is what one network namespace holds.
type Namespace struct {
	// Name is host, or the namespace the reader named.
	Name      string
	Links     []Link
	Routes    []Route
	Rules     []Rule
	Neighbors []Neighbor
	// Sysctls are the allowlisted net sysctls, by path under /proc/sys.
	Sysctls map[string]string
	// Errors are the parts that could not be read, as "part: error".
	Errors []string `json:",omitempty"`
}

// Link is one network interface.
type Link struct {
	Index       int
	Name, Type  string
	State       string // operational state (up, down, unknown, ...)
	Up          bool   `json:",omitempty"` // administratively up
	MTU         int
	Master      string   `json:",omitempty"` // the bridge or bond it is a port of
	MAC         string   `json:",omitempty"`
	Addrs       []string `json:",omitempty"` // CIDR
	NetnsID     int      `json:",omitempty"` // peer namespace id of a veth, when known
	TxQueueLen  int      `json:",omitempty"`
	ParentIndex int      `json:",omitempty"`
	OperDormant bool     `json:",omitempty"`
}

// Route is one route of any table.
type Route struct {
	Table           int
	Family          string // inet, inet6
	Dst             string // CIDR, or default
	Gateway, Source string `json:",omitempty"`
	Dev             string `json:",omitempty"`
	Protocol, Scope string `json:",omitempty"`
	Type            string `json:",omitempty"`
	Priority        int    `json:",omitempty"`
	MTU             int    `json:",omitempty"`
}

// Rule is one policy routing rule.
type Rule struct {
	Family           string
	Priority         int
	Table            int
	Src, Dst         string `json:",omitempty"`
	Mark             string `json:",omitempty"` // 0xVALUE/0xMASK
	IifName, OifName string `json:",omitempty"`
	Invert           bool   `json:",omitempty"`
	Goto             int    `json:",omitempty"`
}

// Neighbor is one ARP/NDP entry.
type Neighbor struct {
	IP, MAC, Dev string
	State        string
}

// SysctlPaths are the net sysctls a Namespace reports, under /proc/sys.
// Per-link rp_filter and forwarding are added for each link.
var SysctlPaths = []string{
	"net/ipv4/ip_forward",
	"net/ipv4/conf/all/forwarding",
	"net/ipv4/conf/all/rp_filter",
	"net/ipv4/conf/default/rp_filter",
	"net/ipv4/conf/all/src_valid_mark",
	"net/ipv6/conf/all/forwarding",
	"net/ipv4/ip_local_port_range",
	"net/netfilter/nf_conntrack_max",
	"net/netfilter/nf_conntrack_count",
}

// NftTable is one nftables table of the host namespace.
type NftTable struct {
	Family, Name string
	Chains       []NftChain
	Sets         []string `json:",omitempty"` // set names
}

// NftChain is one chain and its rules.
type NftChain struct {
	Name     string
	Type     string `json:",omitempty"`
	Hook     string `json:",omitempty"`
	Priority string `json:",omitempty"`
	Policy   string `json:",omitempty"`
	Rules    []NftRule
}

// NftRule is one rule: its handle and each expression in a plain form,
// the expression type and its fields, byte strings in hex (a mark is
// cmp ... Data=0x5fc0e9e5 in host byte order).
type NftRule struct {
	Handle uint64
	Exprs  []string
}

// ConntrackMax is the most flows one read returns.
const ConntrackMax = 2000

// ConntrackFilter narrows a conntrack read; zero fields match everything.
type ConntrackFilter struct {
	// Src and Dst match the original direction's addresses (an address
	// or a prefix such as 10.254.0.0/16).
	Src, Dst string `json:",omitempty"`
	Proto    string `json:",omitempty"` // tcp, udp, icmp, ...
	Mark     string `json:",omitempty"` // 0xVALUE, or 0xVALUE/0xMASK
	Zone     int    `json:",omitempty"`
}

// Flow is one tracked connection.
type Flow struct {
	Family             string
	Proto              string
	Src, Dst           string // original direction, address:port
	ReplySrc, ReplyDst string // reply direction
	Mark               string `json:",omitempty"`
	Zone               int    `json:",omitempty"`
	TimeoutSeconds     uint32 `json:",omitempty"`
	State              string `json:",omitempty"` // TCP state
}

// ConntrackStats is the table's size and the kernel's error counters,
// summed over CPUs (/proc/net/stat/nf_conntrack).
type ConntrackStats struct {
	Count, Max                  uint64
	Drop, EarlyDrop, Invalid    uint64
	InsertFailed, SearchRestart uint64
}

// parse reads the filter's prefixes and mark.
func (f ConntrackFilter) parse() (src, dst netip.Prefix, mark, mask uint64, err error) {
	prefix := func(s string) (netip.Prefix, error) {
		if s == "" {
			return netip.Prefix{}, nil
		}
		if strings.Contains(s, "/") {
			return netip.ParsePrefix(s)
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	var err1, err2 error
	src, err1 = prefix(f.Src)
	dst, err2 = prefix(f.Dst)
	if err1 != nil || err2 != nil {
		return src, dst, 0, 0, fmt.Errorf("conntrack filter: bad address")
	}
	mask = 0xffffffff
	if f.Mark != "" {
		v, m, _ := strings.Cut(f.Mark, "/")
		if mark, err = strconv.ParseUint(v, 0, 32); err != nil {
			return src, dst, 0, 0, fmt.Errorf("conntrack filter: bad mark")
		}
		if m != "" {
			if mask, err = strconv.ParseUint(m, 0, 32); err != nil {
				return src, dst, 0, 0, fmt.Errorf("conntrack filter: bad mark mask")
			}
		}
	}
	return src, dst, mark, mask, nil
}

// Valid says f parses and is short.
func (f ConntrackFilter) Valid() bool {
	if len(f.Src) > 64 || len(f.Dst) > 64 || len(f.Proto) > 16 || len(f.Mark) > 32 || f.Zone < 0 || f.Zone > 0xffff {
		return false
	}
	_, _, _, _, err := f.parse()
	return err == nil
}
