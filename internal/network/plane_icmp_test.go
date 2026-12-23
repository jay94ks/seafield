// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

func v4Packet(src, dst string, proto byte, size int) []byte {
	p := make([]byte, size)
	p[0], p[9] = 0x45, proto
	binary.BigEndian.PutUint16(p[2:4], uint16(size))
	a, b := netip.MustParseAddr(src).As4(), netip.MustParseAddr(dst).As4()
	copy(p[12:16], a[:])
	copy(p[16:20], b[:])
	return p
}

func TestTooBigAnswerIsValid(t *testing.T) {
	p := v4Packet("10.0.0.2", "10.0.0.3", 17, 1400)
	r := icmpTooBigV4(p, 1123)
	if len(r) != 20+8+28 || r[20] != 3 || r[21] != 4 || binary.BigEndian.Uint16(r[26:28]) != 1123 || checksum(r[:20], 0) != 0 || checksum(r[20:], 0) != 0 {
		t.Fatalf("%x", r)
	}
	if string(r[12:16]) != string(p[16:20]) || string(r[16:20]) != string(p[12:16]) {
		t.Fatal("addresses not swapped")
	}
	if string(r[28:]) != string(p[:28]) {
		t.Fatal("the original header and 8 bytes are not quoted")
	}
}

// Never an answer to an ICMP error, a fragment but the first, or a source that
// cannot be answered; an echo request may be answered.
func TestNoAnswerToErrorsFragmentsOrUnanswerableSources(t *testing.T) {
	big := func(mod func(p []byte)) []byte {
		p := v4Packet("10.0.0.2", "10.0.0.3", 17, 1400)
		mod(p)
		return p
	}
	cases := map[string]struct {
		packet []byte
		want   bool
	}{
		"plain":              {big(func([]byte) {}), true},
		"echo request":       {big(func(p []byte) { p[9], p[20] = 1, 8 }), true},
		"unreachable":        {big(func(p []byte) { p[9], p[20] = 1, 3 }), false},
		"time exceeded":      {big(func(p []byte) { p[9], p[20] = 1, 11 }), false},
		"second fragment":    {big(func(p []byte) { binary.BigEndian.PutUint16(p[6:8], 185) }), false},
		"first fragment":     {big(func(p []byte) { binary.BigEndian.PutUint16(p[6:8], 0x2000) }), true},
		"multicast source":   {big(func(p []byte) { copy(p[12:16], []byte{224, 0, 0, 1}) }), false},
		"unspecified source": {big(func(p []byte) { copy(p[12:16], []byte{0, 0, 0, 0}) }), false},
		"broadcast source":   {big(func(p []byte) { copy(p[12:16], []byte{255, 255, 255, 255}) }), false},
		"short":              {[]byte{0x45, 0}, false},
	}
	for name, c := range cases {
		if got := icmpTooBigV4(c.packet, 1123) != nil; got != c.want {
			t.Errorf("%s: answered=%v want %v", name, got, c.want)
		}
	}
	v6 := make([]byte, 100)
	v6[0], v6[6] = 0x60, 17
	copy(v6[8:24], netip.MustParseAddr("fd00::2").AsSlice())
	copy(v6[24:40], netip.MustParseAddr("fd00::3").AsSlice())
	r := icmpNoRouteV6(v6)
	if len(r) != 40+8+100 || r[40] != 1 || r[41] != 0 {
		t.Fatalf("%x", r)
	}
	// the checksum covers the pseudo-header
	pseudo := uint32(0)
	for i := 8; i < 40; i += 2 {
		pseudo += uint32(binary.BigEndian.Uint16(r[i:]))
	}
	pseudo += uint32(len(r)-40) + 58
	if checksum(r[40:], pseudo) != 0 {
		t.Fatal("bad ICMPv6 checksum")
	}
	v6[6], v6[40] = 58, 1 // an ICMPv6 error is never answered
	if icmpNoRouteV6(v6) != nil {
		t.Fatal("answered an ICMPv6 error")
	}
	v6[40] = 128 // an echo request may be
	if icmpNoRouteV6(v6) == nil {
		t.Fatal("did not answer an ICMPv6 echo request")
	}
}

func TestTheAnswerTableIsBoundedAndPerPair(t *testing.T) {
	var l replyLimiter
	now := time.Unix(100, 0)
	a, b := netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("10.0.0.3")
	if !l.allow(a, b, now) || l.allow(a, b, now.Add(500*time.Millisecond)) || !l.allow(b, a, now) || !l.allow(a, b, now.Add(time.Second)) {
		t.Fatal("per-pair interval")
	}
	// A flood of pairs fills the table and then gets no answers, until old
	// entries age out.
	var l2 replyLimiter
	for i := 0; i < replyTable; i++ {
		src := netip.AddrFrom4([4]byte{10, 1, byte(i >> 8), byte(i)})
		if !l2.allow(src, b, now) {
			t.Fatalf("pair %d refused before the table was full", i)
		}
	}
	if l2.allow(netip.MustParseAddr("10.9.9.9"), b, now.Add(10*time.Millisecond)) {
		t.Fatal("the table grew past its bound")
	}
	if !l2.allow(netip.MustParseAddr("10.9.9.9"), b, now.Add(2*time.Second)) {
		t.Fatal("old entries did not age out")
	}
}
