// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// Without bind, a listen address that is not on this server (NAT) is opened
// as every address on its port; with bind, a failure is an error.
func TestListenNodeAddress(t *testing.T) {
	old := listenAddressWait
	listenAddressWait = 20 * time.Millisecond
	defer func() { listenAddressWait = old }()
	var tried []string
	refuse := func(ok string) func(string) error {
		tried = nil
		return func(a string) error {
			tried = append(tried, a)
			if a != ok {
				return syscall.EADDRNOTAVAIL
			}
			return nil
		}
	}
	if err := listenNodeAddress(context.Background(), "192.0.2.77:7443", false, refuse("0.0.0.0:7443")); err != nil || tried[len(tried)-1] != "0.0.0.0:7443" {
		t.Fatal("no fallback", tried, err)
	}
	if err := listenNodeAddress(context.Background(), "[2001:db8::7]:7443", false, refuse("[::]:7443")); err != nil || tried[len(tried)-1] != "[::]:7443" {
		t.Fatal("no IPv6 fallback", tried, err)
	}
	if err := listenNodeAddress(context.Background(), "192.0.2.77:7443", false, refuse("192.0.2.77:7443")); err != nil || len(tried) != 1 {
		t.Fatal("fallback when listen worked", tried, err)
	}
	if err := listenNodeAddress(context.Background(), "10.9.3.4:7443", true, refuse("0.0.0.0:7443")); !errors.Is(err, syscall.EADDRNOTAVAIL) || len(tried) != 1 {
		t.Fatal("explicit bind fell back", tried, err)
	}
	// An address that comes up within the wait is opened, not every address.
	n := 0
	if err := listenNodeAddress(context.Background(), "192.0.2.77:7443", false, func(a string) error {
		if a != "192.0.2.77:7443" {
			t.Fatal("fell back", a)
		}
		if n++; n < 2 {
			return syscall.EADDRNOTAVAIL
		}
		return nil
	}); err != nil {
		t.Fatal("late address", err)
	}
	// A stop ends the wait and opens no other address.
	listenAddressWait = time.Hour
	stopped, stop := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, stop)
	if err := listenNodeAddress(stopped, "192.0.2.77:7443", false, refuse("0.0.0.0:7443")); !errors.Is(err, context.Canceled) || tried[len(tried)-1] != "192.0.2.77:7443" {
		t.Fatal("a stop did not end the wait", tried, err)
	}
	listenAddressWait = 20 * time.Millisecond
	other := errors.New("permission denied")
	if err := listenNodeAddress(context.Background(), "192.0.2.77:7443", false, func(string) error { return other }); !errors.Is(err, other) {
		t.Fatal("another bind error fell back", err)
	}
	// A real foreign address opens on every address.
	if _, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("192.0.2.77")}); errors.Is(err, syscall.EADDRNOTAVAIL) {
		var opened *net.UDPConn
		err = listenNodeAddress(context.Background(), "192.0.2.77:0", false, func(a string) error {
			u, err := net.ResolveUDPAddr("udp", a)
			if err != nil {
				return err
			}
			opened, err = net.ListenUDP("udp", u)
			return err
		})
		if err != nil || opened == nil || !opened.LocalAddr().(*net.UDPAddr).IP.IsUnspecified() {
			t.Fatal("real fallback", err)
		}
		_ = opened.Close()
	}
}
