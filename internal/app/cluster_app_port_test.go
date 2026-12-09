// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

// The node.yaml port forwards to the app while set, and closes when the
// port is removed.
func TestClusterAppPortForwardsAndCloses(t *testing.T) {
	app, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	go func() {
		for {
			c, err := app.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				_, _ = c.Write([]byte("web:" + line))
			}()
		}
	}()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := free.Addr().String()
	free.Close()
	target := netip.MustParseAddrPort(app.Addr().String())
	var p clusterAppPort
	defer p.close()
	if err := p.set(listen, target); err != nil {
		t.Fatal(err)
	}
	if err := p.set(listen, target); err != nil {
		t.Fatal("the same port again", err)
	}
	c, err := net.Dial("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("hi\n"))
	got, _ := bufio.NewReader(c).ReadString('\n')
	c.Close()
	if got != "web:hi\n" {
		t.Fatalf("%q", got)
	}
	if err := p.set("", target); err != nil {
		t.Fatal(err)
	}
	if c, err := net.Dial("tcp", listen); err == nil {
		c.Close()
		t.Fatal("the port stayed open")
	}
	if got := clusterAppListen("192.0.2.10:7443", 8443); got != "192.0.2.10:8443" {
		t.Fatal(got)
	}
	if got := clusterAppListen("192.0.2.10:7443", 0); got != "" {
		t.Fatal(got)
	}
}

// The direct socket is a 0600 Unix socket forwarding to the app; a stale
// socket is replaced, any other file is refused, and close removes it.
func TestClusterAppDirectSocket(t *testing.T) {
	app, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	go func() {
		for {
			c, err := app.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				_, _ = c.Write([]byte("web:" + line))
			}()
		}
	}()
	dir := t.TempDir()
	if got := webDirectSocket(filepath.Join(dir, "sfcdp.sock")); got != filepath.Join(dir, "sfc-web.sock") {
		t.Fatalf("socket = %s", got)
	}
	if got := webDirectSocket(""); got != "/run/sfc-web.sock" {
		t.Fatalf("default socket = %s", got)
	}
	path := webDirectSocket(filepath.Join(dir, "sfcdp.sock"))
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	target := netip.MustParseAddrPort(app.Addr().String())
	var p clusterAppPort
	defer p.close()
	if err := p.set(path, target); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("stat = %v %v", st, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".sfc-sock-*")); len(left) != 0 {
		t.Fatalf("bind directory left: %v", left)
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("hi\n"))
	got, _ := bufio.NewReader(c).ReadString('\n')
	c.Close()
	if got != "web:hi\n" {
		t.Fatalf("%q", got)
	}
	p.close()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("socket left after close")
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.set(plain, target); err == nil {
		t.Fatal("listened over a regular file")
	}
}
