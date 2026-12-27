// SPDX-License-Identifier: Apache-2.0

package services

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

// Look answers from the view the node has applied, says "no" only for a name
// or an address that is not there, and writes nothing.
func TestDNSOwnerLooksAtTheAppliedViewOnly(t *testing.T) {
	d := newDNSFixture(t)
	d.cfg.Names = []DNSName{{Name: "web", Endpoint: "web-four", Generation: 2}}
	d = publishDNS(t, d, d.cfg, 100)
	policy := DNSOwnerPolicy{Catalog: d.f.c, Networks: d.f.n, Authority: d.f.a}
	var refused error
	group := &dnsSocketGroup{started: true}
	o := &DNSOwner{options: DNSOwnerOptions{Current: func(context.Context, string, string) (DNSOwnerPolicy, error) { return policy, refused }}}
	scope := "dns/" + dnsKey(d.cfg.Tenant, d.cfg.ID)
	o.settings.scopes = map[string]settingsScope{scope: {Current: 1}}
	o.settings.slots = map[uint64]settingsSlot{1: {Group: 2}}
	o.sockets = map[uint64]*dnsSocketGroup{2: group}
	look := func(name string) (bool, error) {
		return o.Look(context.Background(), d.cfg.Tenant, d.cfg.ID, name)
	}
	if _, err := look("web"); !errors.Is(err, ErrDNSNotServing) {
		t.Fatal("published and not applied", err)
	}
	o.dns = d.m
	before := encodeDNS(t, o.dns)
	for name, want := range map[string]bool{"web": true, "absent": false} {
		if found, err := look(name); err != nil || found != want {
			t.Fatal(name, found, err)
		}
	}
	policy.Unavailable = []DNSAddressReference{{Endpoint: "web-four", Generation: 2}}
	if found, err := look("web"); err != nil || found {
		t.Fatal("an unavailable address", found, err)
	}
	policy.Unavailable = nil
	group.closed = true
	if _, err := look("web"); !errors.Is(err, ErrDNSNotServing) {
		t.Fatal("a closed socket", err)
	}
	group.closed = false
	refused = errors.Join(ErrDNSRefused, ErrLease)
	if _, err := look("web"); !errors.Is(err, ErrDNSNotServing) || !errors.Is(err, ErrDNSRefused) {
		t.Fatal("a withdrawn network", err)
	}
	if !bytes.Equal(before, encodeDNS(t, o.dns)) {
		t.Fatal("looking changed the view")
	}
}
