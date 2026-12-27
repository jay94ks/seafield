// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// A query that is only not answerable yet is looked at again until it is, and
// no longer than the hold; then it can be refused with SERVFAIL.
func TestDNSQueryIsLookedAtAgain(t *testing.T) {
	refused := errors.New("not yet")
	asks := 0
	if err := retryFor(context.Background(), time.Second, time.Millisecond, func() (bool, error) {
		if asks++; asks < 3 {
			return true, refused
		}
		return false, nil
	}); err != nil || asks != 3 {
		t.Fatal(err, asks)
	}
	started := time.Now()
	if err := retryFor(context.Background(), 30*time.Millisecond, time.Millisecond, func() (bool, error) { return true, refused }); !errors.Is(err, refused) || time.Since(started) < 30*time.Millisecond {
		t.Fatal(err, time.Since(started))
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if err := retryFor(ended, time.Hour, time.Hour, func() (bool, error) { return true, refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	o := DNSOwner{requests: make(chan struct{}, 64)}
	for range maxHeldQueries {
		if !o.hold("10.0.0.1") {
			t.Fatal("not held")
		}
	}
	if o.hold("10.0.0.1") || !o.hold("10.0.0.2") {
		t.Fatal("the bound is per asking address")
	}
	for i := range 7 {
		if !o.hold(fmt.Sprintf("10.0.1.%d", i)) {
			t.Fatal("not held", i)
		}
	}
	if o.hold("10.0.2.1") {
		t.Fatal("waiting queries took more than a quarter of the node's limit")
	}
	for i := range 7 {
		o.unhold(fmt.Sprintf("10.0.1.%d", i))
	}
	o.unhold("10.0.0.2")
	if len(o.held) != 1 || o.holding != maxHeldQueries {
		t.Fatal(o.held)
	}
	request := new(dns.Msg)
	request.SetQuestion("redis.app.test.", dns.TypeA)
	raw, err := request.Pack()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := serverFailure(raw, false)
	var reply dns.Msg
	if err != nil || reply.Unpack(wire) != nil || reply.Id != request.Id || reply.Rcode != dns.RcodeServerFailure {
		t.Fatal(err, reply.Rcode)
	}
}

// A policy the state refuses is not answered from the last read one.
func TestDNSQueryDropsTheKeptPolicyOnARefusal(t *testing.T) {
	var fail error
	o := DNSOwner{options: DNSOwnerOptions{Current: func(context.Context, string, string) (DNSOwnerPolicy, error) {
		return DNSOwnerPolicy{BridgeGeneration: 7}, fail
	}}}
	read := func() error {
		_, err := o.policy(context.Background(), "tenant", "dns")
		return err
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	fail = errors.Join(ErrDNSRefused, ErrLease)
	if err := read(); !errors.Is(err, ErrDNSRefused) {
		t.Fatal("a refused policy answered", err)
	}
	fail = errors.New("the state cannot be read")
	if err := read(); !errors.Is(err, fail) {
		t.Fatal("the dropped policy answered again", err)
	}
}

// While the committed policy cannot be read, the last read one answers.
func TestDNSQueryKeepsTheLastReadPolicy(t *testing.T) {
	var fail error
	o := DNSOwner{options: DNSOwnerOptions{Current: func(context.Context, string, string) (DNSOwnerPolicy, error) {
		return DNSOwnerPolicy{BridgeGeneration: 7}, fail
	}}}
	if _, err := o.policy(context.Background(), "tenant", "dns"); err != nil {
		t.Fatal(err)
	}
	fail = errors.New("between two states")
	if p, err := o.policy(context.Background(), "tenant", "dns"); err != nil || p.BridgeGeneration != 7 {
		t.Fatal(p.BridgeGeneration, err)
	}
	if _, err := o.policy(context.Background(), "tenant", "other"); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	o.policies["tenant/dns"] = readPolicy{at: time.Now().Add(-policyKept)}
	if _, err := o.policy(context.Background(), "tenant", "dns"); !errors.Is(err, fail) {
		t.Fatal(err)
	}
}

// With the next view committed and not yet applied here, the applied one still
// answers: a name it lacks is waited for, and an address being taken away is
// not answered.
func TestDNSAppliedViewAnswersUntilTheNextIsPublished(t *testing.T) {
	d := newDNSFixture(t)
	d = publishDNS(t, d, d.cfg, 190)
	next := ownDNSConfig(d.cfg)
	next.Source++
	next.Serial++
	next.Names = append(next.Names, DNSName{"added", "web-four", 2})
	d = grantDNS(t, d, next)
	var err error
	if d.m, err = d.m.Prepare(d.f.c, d.f.n, d.f.a, "admin", d.cfg.Source, next); err != nil {
		t.Fatal(err)
	}
	if d.m.Applied("first", "dns") == next.Source {
		t.Fatal("applied before publishing")
	}
	_, out := askDNS(t, d, "web.app.sfc.test.", dns.TypeA, 200)
	if len(out.Response.Answer) != 1 {
		t.Fatal("an existing name", out.Response)
	}
	_, out = askDNS(t, d, "added.app.sfc.test.", dns.TypeA, 200)
	if !missedName(dnsWire("added.app.sfc.test.", dns.TypeA), out) {
		t.Fatal("a name of the next view is not waited for", out.Response)
	}
	removed, _ := d.f.a.book.Allocation("web-four")
	if d.f.a, err = d.f.a.BeginStaticRetirement(d.f.c, d.f.n, "admin", d.f.a.Revision(), removed, 201); err != nil {
		t.Fatal(err)
	}
	asked, h, raw := startDNS(t, d, "web.app.sfc.test.", dns.TypeA, 202)
	answer, err := asked.m.Answer(asked.f.c, asked.f.n, asked.f.a, h, raw, asked.clock(202))
	if err == nil && len(answer.Response.Answer) != 0 {
		t.Fatal("an address being taken away was answered", answer.Response)
	}
}

// A name that may still appear is not asked outside while the query waits, and
// a network's remembered state goes once it is old or the network is retired.
func TestDNSWaitingQueryForwardsOnceAndForgets(t *testing.T) {
	looks := 2
	later := func() bool { looks--; return looks >= 0 }
	forward := DNSResult{Forward: &DNSForward{}}
	asked := 0
	for range 3 {
		if !waitsBeforeForward(dnsWait{reason: "may be in the next view"}, forward, later) {
			asked++
		}
	}
	if asked != 1 || waitsBeforeForward(dnsWait{}, forward, later) {
		t.Fatal("asked outside", asked)
	}
	o := DNSOwner{options: DNSOwnerOptions{Current: func(context.Context, string, string) (DNSOwnerPolicy, error) { return DNSOwnerPolicy{}, nil }}}
	o.policies = map[string]readPolicy{"tenant/gone": {at: time.Now().Add(-policyKept)}}
	if _, err := o.policy(context.Background(), "tenant", "dns"); err != nil {
		t.Fatal(err)
	}
	if _, kept := o.policies["tenant/gone"]; kept || len(o.policies) != 1 {
		t.Fatal(o.policies)
	}
	o.viewChanged = map[string]time.Time{"tenant/dns": time.Now()}
	o.forget("tenant", "dns")
	if len(o.policies) != 0 || len(o.viewChanged) != 0 {
		t.Fatal(o.policies, o.viewChanged)
	}
}
