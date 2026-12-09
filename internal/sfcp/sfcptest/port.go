// SPDX-License-Identifier: Apache-2.0

// Package sfcptest gives tests loopback SFCP listen addresses that stay
// theirs when the test binaries of several packages run at once.
package sfcptest

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Port returns "127.0.0.1:N" for a node the test starts later. Probing ":0"
// and closing the socket is not enough: `go test` runs packages as parallel
// processes, and another process's ":0" listener (or its own probe) can be
// handed the same port before this node binds it, so the node fails to
// listen or, worse, dials a node of another test. Port picks below the
// kernel's ephemeral range, which ":0" never returns, and holds an
// exclusive lock file for the port until the test ends, so two test
// processes never pick the same one. A lock left by a killed test expires
// after an hour.
func Port(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(os.TempDir(), "sfc-test-ports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	low, high := 20000, ephemeralLow()
	start := low + rand.IntN(high-low)
	for i := 0; i < high-low; i++ {
		port := low + (start-low+i)%(high-low)
		lock := filepath.Join(dir, strconv.Itoa(port))
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			if st, e := os.Stat(lock); e == nil && time.Since(st.ModTime()) > time.Hour {
				_ = os.Remove(lock)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if !free(address) {
			_ = os.Remove(lock)
			continue
		}
		t.Cleanup(func() { _ = os.Remove(lock) })
		return address
	}
	t.Fatal("no free loopback port below the ephemeral range")
	return ""
}

// free reports whether nothing holds the address over UDP (SFCP is QUIC)
// or TCP.
func free(address string) bool {
	u, err := net.ListenPacket("udp4", address)
	if err != nil {
		return false
	}
	defer u.Close()
	l, err := net.Listen("tcp4", address)
	if err != nil {
		return false
	}
	return l.Close() == nil
}

// ephemeralLow is the bottom of the kernel's ephemeral port range (32768
// when it cannot be read).
func ephemeralLow() int {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err == nil {
		if f := strings.Fields(string(raw)); len(f) == 2 {
			if n, err := strconv.Atoi(f[0]); err == nil && n > 21000 {
				return n
			}
		}
	}
	return 32768
}
