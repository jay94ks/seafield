// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// clusterAppPort is node.yaml cluster_apps.<app>.port: a TCP port on the
// server's own address that sfcd forwards to the app's web port while
// this server runs the app. It is the first way in before any ingress
// route and works apart from ingress; removing port closes it.
type clusterAppPort struct {
	mu     sync.Mutex
	listen string
	target string
	ln     net.Listener
	conns  sync.WaitGroup
}

// set opens listen (host:port, or an absolute path for a root-only Unix
// socket) forwarding to target, or closes it ("" listen).
// Calling it again with the same values keeps the open listener.
func (p *clusterAppPort) set(listen string, target netip.AddrPort) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	want := ""
	if target.IsValid() {
		want = target.String()
	}
	if p.ln != nil && p.listen == listen && p.target == want && listen != "" {
		return nil
	}
	p.closeLocked()
	if listen == "" || want == "" {
		return nil
	}
	var ln net.Listener
	var err error
	if filepath.IsAbs(listen) {
		ln, err = listenRootSocket(listen)
	} else {
		ln, err = net.Listen("tcp", listen)
	}
	if err != nil {
		return err
	}
	p.ln, p.listen, p.target = ln, listen, want
	go p.serve(ln, want)
	return nil
}

func (p *clusterAppPort) serve(ln net.Listener, target string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				logsub.Infof(logsub.Web, "cluster app port: accept stopped")
			}
			return
		}
		p.conns.Add(1)
		go func() {
			defer p.conns.Done()
			forward(c, target)
		}()
	}
}

// forward copies both ways between the client and the app.
func forward(c net.Conn, target string) {
	defer c.Close()
	d := net.Dialer{Timeout: 5 * time.Second}
	u, err := d.Dial("tcp", target)
	if err != nil {
		return
	}
	defer u.Close()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if hc, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = hc.CloseWrite()
		}
		done <- struct{}{}
	}
	go pipe(u, c)
	go pipe(c, u)
	<-done
	<-done
}

func (p *clusterAppPort) closeLocked() {
	if p.ln != nil {
		_ = p.ln.Close()
		p.ln, p.listen, p.target = nil, "", ""
	}
}

// close stops listening. Open connections end on their own.
func (p *clusterAppPort) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeLocked()
}

// clusterAppListen is listen's host with port: the server's own address.
func clusterAppListen(nodeListen string, port uint16) string {
	host, _, err := net.SplitHostPort(nodeListen)
	if err != nil || port == 0 {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

// webDirectSocket is the root-only Unix socket next to the management
// socket that sfcd forwards to sfc-web's direct port while this server
// runs it: the first way in without opening a TCP port (lab X9
// 2026-12-05), reached over SSH with external tools, for example
//
//	socat TCP-LISTEN:8080,bind=127.0.0.1,fork EXEC:"ssh NODE sudo socat STDIO UNIX-CONNECT:/run/sfc-web.sock"
//
// An empty managementSocket is node.yaml without socket:, which the
// management listener reads as sfcp.DefaultManagementSocket; the direct
// socket follows the same default (lab 2026-12-05: jay2 had no socket:
// and so no sfc-web.sock).
func webDirectSocket(managementSocket string) string {
	if managementSocket == "" {
		managementSocket = sfcp.DefaultManagementSocket
	}
	return filepath.Join(filepath.Dir(managementSocket), "sfc-web.sock")
}

// listenRootSocket listens on path as a 0600 socket, replacing a stale
// socket left by an earlier sfcd but never another kind of file.
// The socket is bound inside a fresh 0700 directory next to path, made
// 0600 there, and only then renamed into place, so it is never reachable
// with the umask's wider mode (no process-wide umask change).
func listenRootSocket(path string) (net.Listener, error) {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, errors.New(path + " exists and is not a socket")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".sfc-sock-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	bound := filepath.Join(tmp, "s")
	ln, err := net.Listen("unix", bound)
	if err != nil {
		return nil, err
	}
	ul := ln.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	if err = os.Chmod(bound, 0o600); err == nil {
		err = os.Rename(bound, path)
	}
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return &renamedSocket{UnixListener: ul, path: path}, nil
}

// renamedSocket removes its socket file on Close, which net.UnixListener
// cannot do after the rename because it remembers the bound path.
type renamedSocket struct {
	*net.UnixListener
	path string
	once sync.Once
}

func (l *renamedSocket) Close() error {
	err := l.UnixListener.Close()
	l.once.Do(func() { _ = os.Remove(l.path) })
	return err
}
