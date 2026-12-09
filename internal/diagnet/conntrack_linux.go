// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// Conntrack reads the flows matching f from offset on, at most limit
// (ConntrackMax when 0), how many matched in all, and the stats.
func Conntrack(f ConntrackFilter, offset, limit int) ([]Flow, int, ConntrackStats, error) {
	if limit <= 0 || limit > ConntrackMax {
		limit = ConntrackMax
	}
	match, err := f.matcher()
	if err != nil {
		return nil, 0, ConntrackStats{}, err
	}
	var flows []Flow
	total := 0
	for _, fam := range []netlink.InetFamily{unix.AF_INET, unix.AF_INET6} {
		list, err := netlink.ConntrackTableList(netlink.ConntrackTable, fam)
		if err != nil {
			return nil, 0, ConntrackStats{}, err
		}
		for _, c := range list {
			if !match(c) {
				continue
			}
			if total >= offset && len(flows) < limit {
				flows = append(flows, flowOf(c))
			}
			total++
		}
	}
	if flows == nil {
		flows = []Flow{}
	}
	return flows, total, conntrackStats(), nil
}

func (f ConntrackFilter) matcher() (func(*netlink.ConntrackFlow) bool, error) {
	src, dst, mark, mask, err := f.parse()
	if err != nil {
		return nil, err
	}
	in := func(p netip.Prefix, ip []byte) bool {
		if !p.IsValid() {
			return true
		}
		a, ok := netip.AddrFromSlice(ip)
		return ok && p.Contains(a.Unmap())
	}
	return func(c *netlink.ConntrackFlow) bool {
		return in(src, c.Forward.SrcIP) && in(dst, c.Forward.DstIP) &&
			(f.Proto == "" || protoName(c.Forward.Protocol) == f.Proto) &&
			(f.Mark == "" || uint64(c.Mark)&mask == mark&mask) &&
			(f.Zone == 0 || int(c.Zone) == f.Zone)
	}, nil
}

func flowOf(c *netlink.ConntrackFlow) Flow {
	hp := func(ip []byte, port uint16) string {
		a, ok := netip.AddrFromSlice(ip)
		if !ok {
			return "?"
		}
		return netip.AddrPortFrom(a.Unmap(), port).String()
	}
	fam := "inet"
	if c.FamilyType == unix.AF_INET6 {
		fam = "inet6"
	}
	out := Flow{Family: fam, Proto: protoName(c.Forward.Protocol), Src: hp(c.Forward.SrcIP, c.Forward.SrcPort), Dst: hp(c.Forward.DstIP, c.Forward.DstPort), ReplySrc: hp(c.Reverse.SrcIP, c.Reverse.SrcPort), ReplyDst: hp(c.Reverse.DstIP, c.Reverse.DstPort), Zone: int(c.Zone), TimeoutSeconds: c.TimeOut}
	if c.Mark != 0 {
		out.Mark = fmt.Sprintf("0x%x", c.Mark)
	}
	if t, ok := c.ProtoInfo.(*netlink.ProtoInfoTCP); ok && t != nil {
		out.State = tcpState(t.State)
	}
	return out
}

func protoName(p uint8) string {
	switch p {
	case unix.IPPROTO_TCP:
		return "tcp"
	case unix.IPPROTO_UDP:
		return "udp"
	case unix.IPPROTO_ICMP:
		return "icmp"
	case unix.IPPROTO_ICMPV6:
		return "icmpv6"
	case unix.IPPROTO_SCTP:
		return "sctp"
	case unix.IPPROTO_GRE:
		return "gre"
	}
	return strconv.Itoa(int(p))
}

func tcpState(s uint8) string {
	names := []string{"none", "syn-sent", "syn-recv", "established", "fin-wait", "close-wait", "last-ack", "time-wait", "close", "syn-sent2"}
	if int(s) < len(names) {
		return names[s]
	}
	return strconv.Itoa(int(s))
}

// conntrackStats reads the table size and sums the per-CPU counters.
func conntrackStats() ConntrackStats {
	var st ConntrackStats
	read := func(p string) uint64 {
		b, _ := os.ReadFile(p)
		v, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		return v
	}
	st.Count, st.Max = read("/proc/sys/net/netfilter/nf_conntrack_count"), read("/proc/sys/net/netfilter/nf_conntrack_max")
	b, err := os.ReadFile("/proc/net/stat/nf_conntrack")
	if err != nil {
		return st
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		return st
	}
	head := strings.Fields(lines[0])
	for _, line := range lines[1:] {
		for i, v := range strings.Fields(line) {
			if i >= len(head) {
				break
			}
			n, err := strconv.ParseUint(v, 16, 64)
			if err != nil {
				continue
			}
			switch head[i] {
			case "drop":
				st.Drop += n
			case "early_drop":
				st.EarlyDrop += n
			case "invalid":
				st.Invalid += n
			case "insert_failed":
				st.InsertFailed += n
			case "search_restart":
				st.SearchRestart += n
			}
		}
	}
	return st
}
