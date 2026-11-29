// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func resolverQuery(name string) *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), dns.TypeA)
	return q
}

// The resolver answers only the system pools, tries the upstreams in
// order and lets the domain cache see the answer first.
func TestClusterAppResolverForwardsAndObserves(t *testing.T) {
	dead, live := netip.MustParseAddrPort("1.1.1.1:53"), netip.MustParseAddrPort("9.9.9.9:53")
	var asked []netip.AddrPort
	var seen []netip.Addr
	c := &clusterAppResolver{
		pools:     []netip.Prefix{netip.MustParsePrefix("10.254.16.0/24")},
		upstreams: []netip.AddrPort{dead, live},
		observe: func(source netip.Addr, r *dns.Msg) {
			seen = append(seen, source)
			r.Answer[0].Header().Ttl = 10
		},
		exchange: func(_ context.Context, peer netip.AddrPort, q *dns.Msg, _ bool, _ int) (*dns.Msg, error) {
			asked = append(asked, peer)
			if peer == dead {
				return nil, errors.New("timeout")
			}
			r := new(dns.Msg)
			r.SetReply(q)
			r.Id = 1
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.IPv4(104, 16, 0, 1)}}
			return r, nil
		},
	}
	web := netip.MustParseAddr("10.254.16.2")
	q := resolverQuery("api.anthropic.com")
	r := c.answer(context.Background(), web, q, false)
	if r == nil || r.Rcode != dns.RcodeSuccess || r.Id != q.Id || len(r.Answer) != 1 || r.Answer[0].Header().Ttl != 10 {
		t.Fatal(r)
	}
	if len(asked) != 2 || asked[0] != dead || len(seen) != 1 || seen[0] != web {
		t.Fatal(asked, seen)
	}
	if r := c.answer(context.Background(), netip.MustParseAddr("10.20.0.5"), q, false); r == nil || r.Rcode != dns.RcodeRefused || len(asked) != 2 {
		t.Fatal("a source outside the pools", r)
	}
	c.upstreams = []netip.AddrPort{dead}
	if r := c.answer(context.Background(), web, q, true); r == nil || r.Rcode != dns.RcodeServerFailure || len(seen) != 1 {
		t.Fatal("no upstream answered", r)
	}
}

// set listens on UDP and TCP, answers there, and stops.
func TestClusterAppResolverListens(t *testing.T) {
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	listen := l.LocalAddr().(*net.UDPAddr).AddrPort()
	_ = l.Close()
	c := &clusterAppResolver{exchange: func(_ context.Context, _ netip.AddrPort, q *dns.Msg, _ bool, _ int) (*dns.Msg, error) {
		r := new(dns.Msg)
		r.SetReply(q)
		return r, nil
	}}
	if !c.set(listen, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:53")}) {
		t.Skip("could not listen")
	}
	defer c.close()
	for _, network := range []string{"udp", "tcp"} {
		r, _, err := (&dns.Client{Net: network}).Exchange(resolverQuery("example.com"), listen.String())
		if err != nil || r.Rcode != dns.RcodeSuccess {
			t.Fatal(network, r, err)
		}
	}
	if !c.set(listen, nil, nil) {
		t.Fatal("the same address keeps listening")
	}
	if c.set(netip.AddrPort{}, nil, nil) || len(c.servers) != 0 {
		t.Fatal("not stopped")
	}
}

// A query in progress never holds a stop: set and close return while the
// upstream has not answered (review of #1109).
func TestClusterAppResolverStopsDuringAQuery(t *testing.T) {
	for _, stop := range []string{"set", "close"} {
		l, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Skip(err)
		}
		listen := l.LocalAddr().(*net.UDPAddr).AddrPort()
		_ = l.Close()
		entered, release := make(chan struct{}, 1), make(chan struct{})
		c := &clusterAppResolver{exchange: func(ctx context.Context, _ netip.AddrPort, q *dns.Msg, _ bool, _ int) (*dns.Msg, error) {
			entered <- struct{}{}
			<-release
			r := new(dns.Msg)
			r.SetReply(q)
			return r, nil
		}}
		if !c.set(listen, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:53")}) {
			t.Skip("could not listen")
		}
		go func() {
			_, _, _ = (&dns.Client{Net: "udp", Timeout: 5 * time.Second}).Exchange(resolverQuery("example.com"), listen.String())
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the query never reached the upstream")
		}
		done := make(chan struct{})
		go func() {
			if stop == "set" {
				c.set(netip.AddrPort{}, nil, nil)
			} else {
				c.close()
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal(stop, "waited for the query in progress")
		}
		close(release)
		if stop == "close" && c.set(listen, nil, nil) {
			t.Error("listening again after close")
		}
	}
}
