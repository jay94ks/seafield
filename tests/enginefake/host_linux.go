// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"syscall"

	apinetwork "github.com/moby/moby/api/types/network"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// Docker makes a kernel bridge for each bridge network and a network
// namespace for each running container, joined to its bridges by veth
// links; sfcd reads both back (bridge type, MTU, gateways; routes inside
// the container's namespace, named by its PID and sandbox key). With UseHost
// the fake does the same (needs root): bridges live in its namespace (the
// node's namespace; empty is the test's own), and a running container's
// namespace belongs to a holder process that sleeps until the container
// stops.

// UseHost turns host mode on: bridges go into the network namespace at
// netns (a path such as /proc/<pid>/ns/net; empty is the test's own). It
// may be called while the engine serves.
func (e *Engine) UseHost(netns string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.host, e.hostNetNS = true, netns
}

// sandbox is a running container's namespace: its holder process.
type sandbox struct {
	cmd *exec.Cmd
	// links counts the container's interfaces (eth0, eth1, ...).
	links int
	// stops end the servers Serve started in the namespace: a socket keeps
	// its namespace alive, so they must close with the container.
	stops []func()
}

// hostHandle is a netlink handle in the node's namespace. Close it.
func (e *Engine) hostHandle() (*netlink.Handle, error) {
	if e.hostNetNS == "" {
		return netlink.NewHandle()
	}
	ns, err := netns.GetFromPath(e.hostNetNS)
	if err != nil {
		return nil, err
	}
	defer ns.Close()
	return netlink.NewHandleAt(ns)
}

// createBridgeLink makes n's kernel bridge, up, with each pool's gateway.
func (e *Engine) createBridgeLink(n *netw) error {
	h, err := e.hostHandle()
	if err != nil {
		return err
	}
	defer h.Close()
	name := n.Options["com.docker.network.bridge.name"]
	if n.Driver == sfcDriver {
		// Seafield's sfc driver takes the device name and MTU from sfcd's
		// create hook (purpose 36, hooks.go).
		name = n.Bridge
	}
	if name == "" {
		name = "br-" + n.ID[:12]
	}
	attrs := netlink.NewLinkAttrs()
	attrs.Name = name
	if mtu, err := strconv.Atoi(n.Options["com.docker.network.driver.mtu"]); err == nil && mtu > 0 {
		attrs.MTU = mtu
	}
	if n.MTU > 0 {
		attrs.MTU = n.MTU
	}
	link := &netlink.Bridge{LinkAttrs: attrs}
	if err := h.LinkAdd(link); err != nil {
		if _, found := h.LinkByName(name); found == nil {
			// Another engine in this namespace may own it, so it is not removed.
			return fmt.Errorf("enginefake: host bridge %s already exists (left by a test process that died? remove it with: ip link del %s): %w", name, name, err)
		}
		return err
	}
	n.HostLink = name
	for _, c := range n.IPAM.Config {
		if !c.Subnet.IsValid() {
			continue
		}
		gw := c.Gateway
		if !gw.IsValid() {
			gw = c.Subnet.Masked().Addr().Next()
		}
		addr := &netlink.Addr{IPNet: &net.IPNet{IP: gw.AsSlice(), Mask: net.CIDRMask(c.Subnet.Bits(), gw.BitLen())}}
		if err := h.AddrAdd(link, addr); err != nil {
			_ = h.LinkDel(link)
			return err
		}
	}
	if err := h.LinkSetUp(link); err != nil {
		_ = h.LinkDel(link)
		return err
	}
	if err := e.forwardIPv4(); err != nil {
		_ = h.LinkDel(link)
		return err
	}
	return nil
}

// forwardIPv4 turns packet forwarding on in the node's namespace, as the
// engine does for its bridges: without it a container is unreachable from
// another node. The test's own namespace is left as it is.
func (e *Engine) forwardIPv4() error {
	if e.hostNetNS == "" {
		return nil
	}
	ns, err := netns.GetFromPath(e.hostNetNS)
	if err != nil {
		return err
	}
	defer ns.Close()
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		defer orig.Close()
		if err = netns.Set(ns); err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		err = os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644)
		// The thread must not end here: child nodes die with the thread that
		// started them (Pdeathsig). It stays locked only if it cannot return.
		if back := netns.Set(orig); back != nil {
			done <- back
			return
		}
		runtime.UnlockOSThread()
		done <- err
	}()
	return <-done
}

func (e *Engine) deleteBridgeLink(n *netw) {
	if n.HostLink == "" {
		return
	}
	if h, err := e.hostHandle(); err == nil {
		if link, err := h.LinkByName(n.HostLink); err == nil {
			_ = h.LinkDel(link)
		}
		h.Close()
	}
	n.HostLink = ""
}

// startSandbox gives running c its namespace and joins it to each of its
// bridge networks. The caller holds e.mu.
func (e *Engine) startSandbox(c *ctr) error {
	cmd := exec.Command("sleep", "infinity")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return err
	}
	c.sandbox = &sandbox{cmd: cmd}
	ch, err := c.sandbox.handle()
	if err != nil {
		e.stopSandbox(c)
		return err
	}
	defer ch.Close()
	if lo, err := ch.LinkByName("lo"); err == nil {
		_ = ch.LinkSetUp(lo)
	}
	names := make([]string, 0, len(c.Networks))
	for name := range c.Networks {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := e.connectSandbox(c, e.lookupNetwork(name), c.Networks[name]); err != nil {
			e.stopSandbox(c)
			return err
		}
	}
	return nil
}

func (s *sandbox) pid() int { return s.cmd.Process.Pid }

func (s *sandbox) key() string { return "/proc/" + strconv.Itoa(s.pid()) + "/ns/net" }

func (s *sandbox) handle() (*netlink.Handle, error) {
	ns, err := netns.GetFromPath(s.key())
	if err != nil {
		return nil, err
	}
	defer ns.Close()
	return netlink.NewHandleAt(ns)
}

// connectSandbox joins running c's namespace to n's bridge: a veth whose
// container end is eth<N> with the endpoint's address (the first one also
// carries the default route, as Docker sets). The caller holds e.mu.
func (e *Engine) connectSandbox(c *ctr, n *netw, es *apinetwork.EndpointSettings) error {
	if c.sandbox == nil || n == nil || n.HostLink == "" || es == nil || !es.IPAddress.Is4() {
		return nil
	}
	ip := net.IPNet{IP: es.IPAddress.AsSlice(), Mask: net.CIDRMask(es.IPPrefixLen, 32)}
	var gw net.IP
	if es.Gateway.IsValid() {
		gw = es.Gateway.AsSlice()
	}
	h, err := e.hostHandle()
	if err != nil {
		return err
	}
	defer h.Close()
	bridge, err := h.LinkByName(n.HostLink)
	if err != nil {
		return err
	}
	index := c.sandbox.links
	host, peer := "ve"+c.ID[:10]+strconv.Itoa(index), "vc"+c.ID[:10]+strconv.Itoa(index)
	attrs := netlink.NewLinkAttrs()
	attrs.Name, attrs.MasterIndex, attrs.MTU = host, bridge.Attrs().Index, bridge.Attrs().MTU
	// The veth of this container's last run goes with its namespace, which
	// the kernel tears down on its own time.
	if old, err := h.LinkByName(host); err == nil {
		if err = h.LinkDel(old); err != nil && !errors.As(err, &netlink.LinkNotFoundError{}) {
			return err
		}
	}
	if err = h.LinkAdd(&netlink.Veth{LinkAttrs: attrs, PeerName: peer}); err != nil {
		return err
	}
	c.sandbox.links++
	inner, err := h.LinkByName(peer)
	if err == nil {
		err = h.LinkSetNsPid(inner, c.sandbox.pid())
	}
	if err == nil {
		err = h.LinkSetUp(&netlink.Veth{LinkAttrs: attrs})
	}
	if err != nil {
		return err
	}
	ch, err := c.sandbox.handle()
	if err != nil {
		return err
	}
	defer ch.Close()
	if inner, err = ch.LinkByName(peer); err != nil {
		return err
	}
	name := "eth" + strconv.Itoa(index)
	if err = ch.LinkSetName(inner, name); err == nil {
		err = ch.AddrAdd(inner, &netlink.Addr{IPNet: &ip})
	}
	// The MAC follows the address, so a container that starts again is the
	// same neighbor to the hosts that still hold its ARP entry.
	if err == nil {
		err = ch.LinkSetHardwareAddr(inner, append(net.HardwareAddr{0x02, 0x42}, ip.IP.To4()...))
	}
	if err == nil {
		err = ch.LinkSetUp(inner)
	}
	if err == nil && index == 0 && gw != nil {
		err = ch.RouteAdd(&netlink.Route{LinkIndex: inner.Attrs().Index, Gw: gw})
	}
	return err
}

// stopSandbox ends c's namespace; its veth links go with it. The caller
// holds e.mu.
func (e *Engine) stopSandbox(c *ctr) {
	if c.sandbox == nil {
		return
	}
	for _, stop := range c.sandbox.stops {
		stop()
	}
	_ = c.sandbox.cmd.Process.Kill()
	_ = c.sandbox.cmd.Wait()
	c.sandbox = nil
}

// sandboxOf is the running container's PID and sandbox key for inspect.
func (c *ctr) sandboxOf() (int, string) {
	if c.sandbox == nil {
		return 0, ""
	}
	return c.sandbox.pid(), c.sandbox.key()
}

// Serve starts an HTTP server inside running container ref's network
// namespace, listening on addr ("ip:port" or ":port"), so a test can answer
// where an app's service would. It needs host mode and a running container.
// stop closes the server (the namespace's end closes it too).
func (e *Engine) Serve(ref, addr string, h http.Handler) (stop func(), err error) {
	e.mu.Lock()
	c := e.lookupContainer(ref)
	key := ""
	if c != nil && c.sandbox != nil {
		key = c.sandbox.key()
	}
	e.mu.Unlock()
	if key == "" {
		return nil, fmt.Errorf("enginefake: container %q is not running in a namespace (host mode, started)", ref)
	}
	ns, err := netns.GetFromPath(key)
	if err != nil {
		return nil, err
	}
	defer ns.Close()
	// A thread joins the container's namespace only for the listen call; the
	// socket stays in it.
	type result struct {
		l   net.Listener
		err error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			done <- result{nil, err}
			runtime.UnlockOSThread()
			return
		}
		defer orig.Close()
		if err = netns.Set(ns); err != nil {
			done <- result{nil, err}
			runtime.UnlockOSThread()
			return
		}
		l, err := net.Listen("tcp", addr)
		if back := netns.Set(orig); back != nil {
			// The thread cannot be reused: leave it locked so it ends with the goroutine.
			if l != nil {
				_ = l.Close()
			}
			done <- result{nil, back}
			return
		}
		runtime.UnlockOSThread()
		done <- result{l, err}
	}()
	r := <-done
	if r.err != nil {
		return nil, r.err
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(r.l) }()
	stop = func() { _ = srv.Close() }
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.lookupContainer(ref); c != nil && c.sandbox != nil && c.sandbox.key() == key {
		c.sandbox.stops = append(c.sandbox.stops, stop)
	} else {
		stop() // the container ended while the server started
		return nil, fmt.Errorf("enginefake: container %q ended while its server started", ref)
	}
	return stop, nil
}
