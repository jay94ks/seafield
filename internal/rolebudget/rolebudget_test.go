// SPDX-License-Identifier: Apache-2.0

package rolebudget

import (
	"errors"
	"testing"
)

func c(conns, bytes int64) Cost { return Cost{conns, bytes} }

// One node plays ingress and relay under one budget: each total splits
// between them, each fills its own share and no more, and neither takes from
// the other.
func TestOneNodeHoldsGatewayAndRelayUnderOneBudget(t *testing.T) {
	b := New(1000, 1<<20)
	b.Enable(Ingress)
	b.Enable(Relay)
	if b.Share(Ingress) != c(500, 1<<19) || b.Share(Relay) != c(500, 1<<19) {
		t.Fatal(b.Share(Ingress), b.Share(Relay))
	}
	if err := b.Use(Ingress, c(500, 0)); err != nil {
		t.Fatal(err)
	}
	if err := b.Use(Ingress, c(1, 0)); !errors.Is(err, ErrOverShare) {
		t.Fatal(err)
	}
	if err := b.Use(Relay, c(500, 0)); err != nil {
		t.Fatal("a full ingress took from relay:", err)
	}
	if err := b.Use(Relay, c(1, 0)); !errors.Is(err, ErrOverShare) {
		t.Fatal(err)
	}
	b.Release(Ingress, c(100, 0))
	if err := b.Use(Ingress, c(100, 0)); err != nil {
		t.Fatal(err)
	}
}

// The two units are separate limits with one cost: bytes can run out while
// connections remain, and then the whole cost is refused and nothing is
// taken of either unit.
func TestEitherUnitRefusesTheWholeCost(t *testing.T) {
	b := New(100, 1000)
	b.Enable(Relay)
	b.Enable(VPN)
	// Relay's share: 50 connections, 500 bytes.
	for i := 0; i < 4; i++ {
		if err := b.Use(Relay, c(1, 100)); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := b.Use(Relay, c(1, 101)); !errors.Is(err, ErrOverShare) {
		t.Fatal("bytes past the share:", err)
	}
	if got := b.Used(Relay); got != c(4, 400) {
		t.Fatal("a refused cost was partly taken:", got)
	}
	if err := b.Use(Relay, c(1, 100)); err != nil {
		t.Fatal(err)
	}
	if err := b.Use(Relay, c(1, 0)); err != nil {
		t.Fatal("a cost with no bytes only needs a connection:", err)
	}
	if err := b.Use(VPN, c(50, 500)); err != nil {
		t.Fatal("relay's use took from VPN:", err)
	}
	if err := b.Use(VPN, c(1, 0)); !errors.Is(err, ErrOverShare) {
		t.Fatal(err)
	}
}

// A role that is off has no share and takes no use; switching one on or off
// moves the others' shares at once, and a share that shrinks below the use in
// flight refuses new use without closing what is open.
func TestRolesToggleLiveWithoutClosingOpenUse(t *testing.T) {
	b := New(900, 9000)
	b.Enable(Relay)
	if err := b.Use(VPN, c(1, 0)); !errors.Is(err, ErrRoleOff) {
		t.Fatal(err)
	}
	if b.Share(Relay) != c(900, 9000) {
		t.Fatal(b.Share(Relay))
	}
	if err := b.Use(Relay, c(800, 8000)); err != nil {
		t.Fatal(err)
	}
	b.Enable(Ingress)
	b.Enable(VPN)
	if b.Share(Relay) != c(300, 3000) || b.Share(Ingress) != c(300, 3000) || b.Share(VPN) != c(300, 3000) {
		t.Fatal("three roles split a third each:", b.Share(Relay), b.Share(Ingress), b.Share(VPN))
	}
	if b.Used(Relay) != c(800, 8000) {
		t.Fatal("open use was cut:", b.Used(Relay))
	}
	if err := b.Use(Relay, c(1, 0)); !errors.Is(err, ErrOverShare) {
		t.Fatal("a shrunk share takes no new use:", err)
	}
	b.Disable(Ingress)
	b.Disable(VPN)
	b.Release(Relay, c(700, 7000))
	if b.Share(Relay) != c(900, 9000) || b.Used(Relay) != c(100, 1000) {
		t.Fatal(b.Share(Relay), b.Used(Relay))
	}
}

// An operator fraction fixes a role's share of both units and the rest split
// what is left equally.
func TestFractionsApplyToBothUnits(t *testing.T) {
	b := New(1000, 100000)
	for _, r := range []Role{Ingress, Relay, VPN} {
		b.Enable(r)
	}
	if err := b.SetFraction(Ingress, 0.7); err != nil {
		t.Fatal(err)
	}
	if b.Share(Ingress) != c(700, 70000) || b.Share(Relay) != c(150, 15000) || b.Share(VPN) != c(150, 15000) {
		t.Fatal(b.Share(Ingress), b.Share(Relay), b.Share(VPN))
	}
	if err := b.SetFraction(Relay, 0.4); !errors.Is(err, ErrFraction) {
		t.Fatal("fractions past 1:", err)
	}
	if err := b.SetFraction(Ingress, 0.4); err != nil {
		t.Fatal(err)
	}
	if b.Share(Relay) != c(300, 30000) || b.Share(VPN) != c(300, 30000) {
		t.Fatal(b.Share(Relay), b.Share(VPN))
	}
	if err := b.SetFraction(Ingress, 0); err != nil {
		t.Fatal(err)
	}
	b.Disable(VPN)
	if b.Share(Ingress) != c(500, 50000) || b.Share(Relay) != c(500, 50000) {
		t.Fatal(b.Share(Ingress), b.Share(Relay))
	}
	b.SetTotal(100, 1000)
	if b.Share(Ingress) != c(50, 500) {
		t.Fatal(b.Share(Ingress))
	}
}
