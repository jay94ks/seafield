// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// A failed build names what was refused, by the name the build asked for
// when there is one, and the command that allows it.
func TestBlockedBuildDestinationsAreNamed(t *testing.T) {
	var s buildResolvers
	job := [32]byte{1}
	answer := new(dns.Msg)
	answer.SetQuestion("Registry.Example.ORG.", dns.TypeA)
	answer.Answer = []dns.RR{&dns.A{A: net.ParseIP("93.184.216.34")}}
	s.remember(job, answer)
	public, private := netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.1.2.3")
	name := func(a netip.Addr) string { return s.name(job, a) }
	open := func(network.BlockedDestination, string) string { return "" }
	blocked := []network.BlockedDestination{{Addr: private, Protocol: unix.IPPROTO_UDP, Port: 53}, {Addr: public, Protocol: unix.IPPROTO_TCP, Port: 443}}
	note := blockedNote("one", blocked, name, open)
	want := "the build network refused 10.1.2.3:53/udp, 93.184.216.34:443/tcp (registry.example.org). To allow: sfcli egress allow add registry.example.org --tenant one"
	if note != want {
		t.Fatal(note)
	}
	if note := blockedNote("one", blocked[:1], name, open); !strings.HasSuffix(note, "sfcli egress allow add 10.1.2.3 --cluster") {
		t.Fatal(note)
	}
	for i := range 5 {
		blocked = append(blocked, network.BlockedDestination{Addr: netip.AddrFrom4([4]byte{93, 184, 216, byte(40 + i)}), Protocol: unix.IPPROTO_TCP, Port: 80})
	}
	if note := blockedNote("one", blocked, name, open); !strings.Contains(note, " and 4 more.") {
		t.Fatal(note)
	}
	if blockedNote("one", nil, name, open) != "" {
		t.Fatal("a note with nothing refused")
	}
	// A long reason gives way to the note, and the note is added once.
	got := withBlocked(strings.Repeat("x", imagebuild.MaxResultReason), note)
	if withBlocked("", note) != note || len(got) > imagebuild.MaxResultReason || !strings.HasSuffix(got, "--tenant one") || withBlocked(got, note) != got {
		t.Fatal(len(got), got)
	}
}

// A name a shell would read as more than a word is not kept, and a
// destination allowing cannot open gets its reason instead of the command.
func TestBlockedAdviceIsSafeAndOpens(t *testing.T) {
	var s buildResolvers
	job := [32]byte{2}
	for _, asked := range []string{"$(id)&&x|`w`.example.org.", "a;b.example.org.", "*.example.org.", "_x.example.org."} {
		answer := new(dns.Msg)
		answer.Question = []dns.Question{{Name: asked, Qtype: dns.TypeA}}
		answer.Answer = []dns.RR{&dns.A{A: net.ParseIP("93.184.216.34")}}
		s.remember(job, answer)
		if got := s.name(job, netip.MustParseAddr("93.184.216.34")); got != "" {
			t.Errorf("%q kept as %q", asked, got)
		}
	}
	deny := netpolicy.DenySet{}
	for _, text := range []string{"151.101.0.0/24", "ads.example.org"} {
		e, err := netpolicy.Egress.Parse(netpolicy.Tenant, netpolicy.Deny, text)
		if err != nil {
			t.Fatal(err)
		}
		deny = append(deny, netpolicy.Denial{Entry: e, From: netpolicy.Origin{Level: netpolicy.Tenant}})
	}
	inside := []netip.Prefix{netip.MustParsePrefix("10.7.0.0/24")}
	names := map[string]string{"93.184.216.34": "ads.example.org"}
	name := func(a netip.Addr) string { return names[a.String()] }
	closed := func(b network.BlockedDestination, n string) string { return closedReason(deny, inside, b, n) }
	var blocked []network.BlockedDestination
	for _, a := range []string{"10.254.0.2", "10.7.0.5", "151.101.0.223", "93.184.216.34"} {
		blocked = append(blocked, network.BlockedDestination{Addr: netip.MustParseAddr(a), Protocol: unix.IPPROTO_TCP, Port: 80})
	}
	want := "the build network refused 10.254.0.2:80/tcp [a reserved or cluster address], 10.7.0.5:80/tcp [an address inside the cluster], 151.101.0.223:80/tcp [on the deny list] and 1 more"
	if got := blockedNote("one", blocked, name, closed); got != want {
		t.Fatal(got)
	}
	blocked = append(blocked, network.BlockedDestination{Addr: netip.MustParseAddr("8.8.8.8"), Protocol: unix.IPPROTO_TCP, Port: 443})
	if got := blockedNote("one", blocked, name, closed); !strings.HasSuffix(got, " and 2 more. To allow: sfcli egress allow add 8.8.8.8 --tenant one") {
		t.Fatal(got)
	}
}
