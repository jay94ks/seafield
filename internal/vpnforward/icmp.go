// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"encoding/binary"
	"errors"
	"net/netip"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// ParseIP checks that packet is one whole IPv4 or IPv6 packet and returns its
// source and destination.
func ParseIP(packet []byte) (src, dst netip.Addr, ok bool) {
	if len(packet) < 1 {
		return
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 || int(packet[0]&15)*4 < 20 || int(binary.BigEndian.Uint16(packet[2:4])) != len(packet) {
			return
		}
		src, _ = netip.AddrFromSlice(packet[12:16])
		dst, _ = netip.AddrFromSlice(packet[16:20])
	case 6:
		if len(packet) < 40 || int(binary.BigEndian.Uint16(packet[4:6]))+40 != len(packet) {
			return
		}
		src, _ = netip.AddrFromSlice(packet[8:24])
		dst, _ = netip.AddrFromSlice(packet[24:40])
	default:
		return
	}
	return src, dst, src.IsValid() && dst.IsValid()
}

// trySend sends and turns "too big" into the ICMP reply for the packet's
// sender. Any other failure drops the packet like a lost one.
func trySend(l Link, to sfcp.Identity, kind uint8, app [32]byte, packet []byte) (reply []byte, sent bool) {
	err := l.SendIngressVPN(to, kind, app, packet)
	if err == nil {
		return nil, true
	}
	var big *sfcp.IngressVPNTooBigError
	if errors.As(err, &big) {
		return ICMPTooBig(packet, big.Limit), false
	}
	return nil, false
}

// ICMPTooBig builds the answer to the sender of packet, which is larger than
// mtu: IPv4 "fragmentation needed" (type 3 code 4, next-hop MTU) or ICMPv6
// "packet too big". The reply comes from the packet's destination, as a router
// on the path would send it, and quotes the head of the packet. It is nil when
// packet is not a whole IP packet or is itself an ICMP error (no error about an
// error).
func ICMPTooBig(packet []byte, mtu int) []byte {
	src, dst, ok := ParseIP(packet)
	if !ok || mtu < 0 {
		return nil
	}
	if packet[0]>>4 == 4 {
		if packet[9] == 1 && len(packet) > 20 && packet[20] != 0 && packet[20] != 8 {
			return nil
		}
		quote := packet[:min(len(packet), int(packet[0]&15)*4+8)]
		msg := make([]byte, 8+len(quote))
		msg[0], msg[1] = 3, 4
		binary.BigEndian.PutUint16(msg[6:8], uint16(min(mtu, 65535)))
		copy(msg[8:], quote)
		binary.BigEndian.PutUint16(msg[2:4], checksum(msg))
		out := make([]byte, 20+len(msg))
		out[0] = 0x45
		binary.BigEndian.PutUint16(out[2:4], uint16(len(out)))
		out[8], out[9] = 64, 1
		copy(out[12:16], dst.AsSlice())
		copy(out[16:20], src.AsSlice())
		binary.BigEndian.PutUint16(out[10:12], checksum(out[:20]))
		copy(out[20:], msg)
		return out
	}
	if packet[6] == 58 && len(packet) > 40 && packet[40] < 128 {
		return nil // an ICMPv6 error
	}
	quote := packet[:min(len(packet), 1280-40-8)]
	msg := make([]byte, 8+len(quote))
	msg[0] = 2
	binary.BigEndian.PutUint32(msg[4:8], uint32(mtu))
	copy(msg[8:], quote)
	out := make([]byte, 40+len(msg))
	out[0] = 0x60
	binary.BigEndian.PutUint16(out[4:6], uint16(len(msg)))
	out[6], out[7] = 58, 64
	copy(out[8:24], dst.AsSlice())
	copy(out[24:40], src.AsSlice())
	copy(out[40:], msg)
	// The checksum covers the pseudo header.
	pseudo := make([]byte, 0, 40+len(msg))
	pseudo = append(pseudo, out[8:40]...)
	pseudo = binary.BigEndian.AppendUint32(pseudo, uint32(len(msg)))
	pseudo = append(pseudo, 0, 0, 0, 58)
	pseudo = append(pseudo, msg...)
	binary.BigEndian.PutUint16(out[42:44], checksum(pseudo))
	return out
}

func checksum(b []byte) uint16 {
	var sum uint32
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
