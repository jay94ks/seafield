// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/binary"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// A packet the plane refuses to send on a path that cannot carry it is
// answered like a router would: ICMP "fragmentation needed" with the path's
// limit for an IPv4 packet that is too big (also one without DF: Linux
// fragments a large UDP datagram locally and its fragments carry no DF, and
// without the answer the sender never learns the limit), and ICMPv6
// "no route" for an IPv6 packet that may not use a relay path. The answer is
// written into the TUN, to the sender, as if it came from the destination.
//
// It is never sent for an ICMP error, for a fragment but the first, or for a
// packet whose source cannot be answered, and each (source, destination) pair
// gets at most one answer per replyEvery from a bounded table.
const (
	replyEvery  = time.Second
	replyTable  = 256
	icmpQuoteV4 = 8   // bytes of the original's payload after its IP header
	icmpQuoteV6 = 232 // keeps the ICMPv6 message inside 280 bytes
)

type replyKey struct{ src, dst netip.Addr }

type replyLimiter struct {
	mu   sync.Mutex
	last map[replyKey]time.Time
}

// allow says whether an answer for (src, dst) may be sent at now, and
// records it. The table is bounded: when full, answered pairs older than
// replyEvery are dropped, and if none is, nothing is answered.
func (l *replyLimiter) allow(src, dst netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[replyKey]time.Time{}
	}
	k := replyKey{src, dst}
	if at, ok := l.last[k]; ok && now.Sub(at) < replyEvery {
		return false
	}
	if _, ok := l.last[k]; !ok && len(l.last) >= replyTable {
		for key, at := range l.last {
			if now.Sub(at) >= replyEvery {
				delete(l.last, key)
			}
		}
		if len(l.last) >= replyTable {
			return false
		}
	}
	l.last[k] = now
	return true
}

func checksum(b []byte, initial uint32) uint16 {
	sum := initial
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// answerable says whether the packet may be answered with an ICMP error.
func answerable(packet []byte) bool {
	if len(packet) < 1 {
		return false
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return false
		}
		ihl := int(packet[0]&0x0f) * 4
		if ihl < 20 || len(packet) < ihl {
			return false
		}
		if binary.BigEndian.Uint16(packet[6:8])&0x1fff != 0 {
			return false // not the first fragment
		}
		if packet[9] == 1 && len(packet) > ihl {
			t := packet[ihl]
			if t != 0 && t != 8 { // only an echo may be answered, never an error or other ICMP
				return false
			}
		}
		src := netip.AddrFrom4([4]byte(packet[12:16]))
		return !src.IsUnspecified() && !src.IsMulticast() && src != netip.AddrFrom4([4]byte{255, 255, 255, 255})
	case 6:
		if len(packet) < 40 {
			return false
		}
		next := packet[6]
		if next == 44 { // fragment header: only the first fragment is answered
			if len(packet) < 48 || binary.BigEndian.Uint16(packet[42:44])&0xfff8 != 0 {
				return false
			}
		}
		if next == 58 && len(packet) > 40 && packet[40] < 128 {
			return false // an ICMPv6 error
		}
		src := netip.AddrFrom16([16]byte(packet[8:24]))
		return !src.IsUnspecified() && !src.IsMulticast()
	}
	return false
}

// icmpTooBigV4 answers an IPv4 packet that does not fit limit: type 3 code 4
// with the next-hop MTU, from the packet's destination to its source.
func icmpTooBigV4(packet []byte, limit int) []byte {
	if !answerable(packet) || packet[0]>>4 != 4 || limit < 68 || limit > 65535 {
		return nil
	}
	ihl := int(packet[0]&0x0f) * 4
	quote := min(len(packet), ihl+icmpQuoteV4)
	out := make([]byte, 20+8+quote)
	out[0], out[8], out[9] = 0x45, 64, 1
	binary.BigEndian.PutUint16(out[2:4], uint16(len(out)))
	copy(out[12:16], packet[16:20]) // from the destination
	copy(out[16:20], packet[12:16]) // to the source
	binary.BigEndian.PutUint16(out[10:12], checksum(out[:20], 0))
	out[20], out[21] = 3, 4
	binary.BigEndian.PutUint16(out[26:28], uint16(limit))
	copy(out[28:], packet[:quote])
	binary.BigEndian.PutUint16(out[22:24], checksum(out[20:], 0))
	return out
}

// icmpNoRouteV6 answers an IPv6 packet that may not take a relay path:
// destination unreachable, no route (type 1 code 0), from the packet's
// destination to its source.
func icmpNoRouteV6(packet []byte) []byte {
	if !answerable(packet) || packet[0]>>4 != 6 {
		return nil
	}
	quote := min(len(packet), icmpQuoteV6)
	out := make([]byte, 40+8+quote)
	out[0] = 0x60
	binary.BigEndian.PutUint16(out[4:6], uint16(8+quote))
	out[6], out[7] = 58, 64
	copy(out[8:24], packet[24:40])
	copy(out[24:40], packet[8:24])
	out[40], out[41] = 1, 0
	copy(out[48:], packet[:quote])
	pseudo := uint32(0)
	for i := 8; i < 40; i += 2 {
		pseudo += uint32(binary.BigEndian.Uint16(out[i:]))
	}
	pseudo += uint32(8+quote) + 58
	binary.BigEndian.PutUint16(out[42:44], checksum(out[40:], pseudo))
	return out
}

// relayFits says why a packet may not go on peer's path when it is a path
// through a relay ("" when it may): relay paths carry IPv4 only, and a packet
// larger than the path's limit now does not fit. The path is the one carries
// uses (pathFor): a bridged pair has one per network.
func (p *PacketPlane) relayFits(peer PacketPeer, network [16]byte, packet []byte) string {
	if peer.Session == nil || peer.Session.Via() == "" {
		return ""
	}
	if len(packet) > 0 && packet[0]>>4 != 4 {
		return "relay paths carry IPv4 only"
	}
	path, ok := p.pathFor(peer, network)
	if !ok {
		return "the relay path of the destination's network is not current"
	}
	if limit := peer.Session.PathLimit(path); len(packet) > limit {
		return "the packet does not fit the relay path (limit " + strconv.Itoa(limit) + ")"
	}
	return ""
}

// answerFor builds the answer to a packet relayFits refused, at most one per
// (source, destination) pair per replyEvery; nil when none is due.
func (p *PacketPlane) answerFor(peer PacketPeer, network [16]byte, packet []byte) []byte {
	src, dst, err := PacketAddresses(packet)
	if err != nil || !p.replies.allow(src, dst, time.Now()) {
		return nil
	}
	if packet[0]>>4 == 4 {
		path, _ := p.pathFor(peer, network)
		return icmpTooBigV4(packet, peer.Session.PathLimit(path))
	}
	return icmpNoRouteV6(packet)
}

// answerSender writes an answer into the TUN, to the packet's sender. It is
// called without the plane's lock held.
func (p *PacketPlane) answerSender(answer []byte) {
	if len(answer) == 0 {
		return
	}
	p.flowIO.RLock()
	defer p.flowIO.RUnlock()
	if p.ctx.Err() == nil {
		_, _ = p.io.Write(answer)
	}
}
