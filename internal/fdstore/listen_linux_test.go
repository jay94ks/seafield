// SPDX-License-Identifier: Apache-2.0

package fdstore

import (
	"net"
	"os"
	"testing"
	"time"
)

// A listener an earlier sfcd stored keeps accepting into its backlog while
// no process serves it, and the next sfcd takes it back by name: a client
// that connected in between is served, not refused (근본 수정 2).
func TestListenTakesBackStoredSocket(t *testing.T) {
	first, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := first.Addr().String()
	name := ListenName("sfc-test", "tcp4", address)
	stored, err := first.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close() // the old sfcd exits; the store's copy still listens

	client, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		t.Fatal("refused while the stored socket listened:", err)
	}
	defer client.Close()

	SetInheritedFDs(map[string][]*os.File{name: {stored}})
	next, err := Listen(name, "tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	_ = next.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	served, err := next.Accept()
	if err != nil {
		t.Fatal("the queued connection was lost:", err)
	}
	_ = served.Close()
	if len(FDNames()) != 0 {
		t.Fatal("inherited socket not taken")
	}
}

// A stored socket of another address is not reused, and ForgetUnused drops
// sockets the configuration no longer names.
func TestListenIgnoresOtherAddressAndForgetsUnused(t *testing.T) {
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := other.(*net.TCPListener).File()
	_ = other.Close()
	SetInheritedFDs(map[string][]*os.File{"sfc-test.tcp4.wrong": {f}})
	l, err := Listen("sfc-test.tcp4.wrong", "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if l.Addr().String() == other.Addr().String() {
		t.Fatal("reused a socket of another address")
	}
	_ = l.Close()

	gone, _ := net.Listen("tcp4", "127.0.0.1:0")
	g, _ := gone.(*net.TCPListener).File()
	_ = gone.Close()
	SetInheritedFDs(map[string][]*os.File{"sfc-test.tcp4.gone": {g}, "elsewhere": {}})
	ForgetUnused("sfc-test", map[string]bool{})
	names := FDNames()
	if len(names) != 1 || names[0] != "elsewhere" {
		t.Fatal("unused stored socket kept or another prefix dropped:", names)
	}
	if _, err := net.DialTimeout("tcp4", gone.Addr().String(), time.Second); err == nil {
		t.Fatal("a forgotten socket still accepts")
	}
}
