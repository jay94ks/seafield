// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// Host reads the namespace sfcd runs in.
func Host() Namespace {
	h, err := netlink.NewHandle()
	if err != nil {
		return Namespace{Name: "host", Errors: []string{"netlink: " + err.Error()}}
	}
	defer h.Close()
	return read("host", h, "/proc/sys")
}

func read(name string, h *netlink.Handle, procSys string) Namespace {
	ns := Namespace{Name: name, Links: []Link{}, Routes: []Route{}, Rules: []Rule{}, Neighbors: []Neighbor{}, Sysctls: map[string]string{}}
	fail := func(part string, err error) { ns.Errors = append(ns.Errors, part+": "+err.Error()) }
	links, err := h.LinkList()
	if err != nil {
		fail("links", err)
	}
	names := map[int]string{}
	for _, l := range links {
		names[l.Attrs().Index] = l.Attrs().Name
	}
	for _, l := range links {
		a := l.Attrs()
		out := Link{Index: a.Index, Name: a.Name, Type: l.Type(), State: a.OperState.String(), Up: a.Flags&net.FlagUp != 0, MTU: a.MTU, Master: names[a.MasterIndex], TxQueueLen: a.TxQLen, ParentIndex: a.ParentIndex, NetnsID: a.NetNsID}
		if len(a.HardwareAddr) > 0 {
			out.MAC = a.HardwareAddr.String()
		}
		if out.NetnsID < 0 {
			out.NetnsID = 0
		}
		addrs, err := h.AddrList(l, netlink.FAMILY_ALL)
		if err != nil {
			fail("addrs "+a.Name, err)
		}
		for _, ad := range addrs {
			out.Addrs = append(out.Addrs, ad.IPNet.String())
		}
		ns.Links = append(ns.Links, out)
	}
	for _, family := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		fam := familyName(family)
		routes, err := h.RouteListFiltered(family, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
		if err != nil {
			fail("routes "+fam, err)
		}
		for _, r := range routes {
			dst := "default"
			if r.Dst != nil {
				dst = r.Dst.String()
			}
			out := Route{Table: r.Table, Family: fam, Dst: dst, Dev: names[r.LinkIndex], Protocol: r.Protocol.String(), Scope: r.Scope.String(), Type: routeType(r.Type), Priority: r.Priority, MTU: r.MTU}
			if r.Gw != nil {
				out.Gateway = r.Gw.String()
			}
			if r.Src != nil {
				out.Source = r.Src.String()
			}
			ns.Routes = append(ns.Routes, out)
		}
		rules, err := h.RuleList(family)
		if err != nil {
			fail("rules "+fam, err)
		}
		for _, r := range rules {
			out := Rule{Family: fam, Priority: r.Priority, Table: r.Table, IifName: r.IifName, OifName: r.OifName, Invert: r.Invert, Goto: r.Goto}
			if r.Src != nil {
				out.Src = r.Src.String()
			}
			if r.Dst != nil {
				out.Dst = r.Dst.String()
			}
			if r.Mark != 0 || r.Mask != nil {
				out.Mark = fmt.Sprintf("0x%x", r.Mark)
				if r.Mask != nil {
					out.Mark += fmt.Sprintf("/0x%x", *r.Mask)
				}
			}
			ns.Rules = append(ns.Rules, out)
		}
		neighs, err := h.NeighList(0, family)
		if err != nil {
			fail("neighbors "+fam, err)
		}
		for _, n := range neighs {
			if n.IP == nil {
				continue
			}
			out := Neighbor{IP: n.IP.String(), Dev: names[n.LinkIndex], State: neighState(n.State)}
			if len(n.HardwareAddr) > 0 {
				out.MAC = n.HardwareAddr.String()
			}
			ns.Neighbors = append(ns.Neighbors, out)
		}
	}
	paths := append([]string(nil), SysctlPaths...)
	for _, l := range ns.Links {
		if validName(l.Name) {
			paths = append(paths, "net/ipv4/conf/"+l.Name+"/rp_filter", "net/ipv4/conf/"+l.Name+"/forwarding")
		}
	}
	for _, p := range paths {
		if procSys == "" {
			break
		}
		b, err := os.ReadFile(filepath.Join(procSys, p))
		if err == nil {
			ns.Sysctls[p] = strings.Join(strings.Fields(string(b)), " ")
		}
	}
	sort.Slice(ns.Routes, func(a, b int) bool {
		x, y := ns.Routes[a], ns.Routes[b]
		if x.Table != y.Table {
			return x.Table < y.Table
		}
		return x.Family+x.Dst < y.Family+y.Dst
	})
	return ns
}

// validName keeps link names out of path tricks for the sysctl reads.
func validName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.ContainsAny(n, "/\x00") && len(n) <= unix.IFNAMSIZ
}

func familyName(f int) string {
	if f == netlink.FAMILY_V6 {
		return "inet6"
	}
	return "inet"
}

func routeType(t int) string {
	switch t {
	case unix.RTN_UNICAST:
		return ""
	case unix.RTN_LOCAL:
		return "local"
	case unix.RTN_BROADCAST:
		return "broadcast"
	case unix.RTN_BLACKHOLE:
		return "blackhole"
	case unix.RTN_UNREACHABLE:
		return "unreachable"
	case unix.RTN_PROHIBIT:
		return "prohibit"
	case unix.RTN_MULTICAST:
		return "multicast"
	case unix.RTN_ANYCAST:
		return "anycast"
	}
	return fmt.Sprintf("type-%d", t)
}

func neighState(s int) string {
	for _, n := range []struct {
		bit  int
		name string
	}{{netlink.NUD_PERMANENT, "permanent"}, {netlink.NUD_NOARP, "noarp"}, {netlink.NUD_REACHABLE, "reachable"}, {netlink.NUD_STALE, "stale"}, {netlink.NUD_DELAY, "delay"}, {netlink.NUD_PROBE, "probe"}, {netlink.NUD_FAILED, "failed"}, {netlink.NUD_INCOMPLETE, "incomplete"}} {
		if s&n.bit != 0 {
			return n.name
		}
	}
	return "none"
}

// ErrNamespace says the container's namespace could not be confirmed: its
// sandbox and its running process must name the same namespace, and it
// must not be the host's.
var ErrNamespace = errors.New("diagnet: container network namespace not confirmed")

// Container reads the network namespace of a running container: its
// sandbox file (the engine's SandboxKey) and pid must name the same
// namespace, which is not this process's. Sysctls are read on a locked
// thread that enters the namespace and leaves it again.
func Container(name, sandboxKey string, pid int) (Namespace, error) {
	if sandboxKey == "" || pid < 1 {
		return Namespace{}, ErrNamespace
	}
	f, err := os.Open(sandboxKey)
	if err != nil {
		return Namespace{}, err
	}
	defer f.Close()
	owned, err1 := f.Stat()
	byPid, err2 := os.Stat(fmt.Sprintf("/proc/%d/ns/net", pid))
	self, err3 := os.Stat("/proc/self/ns/net")
	if err := errors.Join(err1, err2, err3); err != nil {
		return Namespace{}, err
	}
	if !os.SameFile(owned, byPid) || os.SameFile(owned, self) {
		return Namespace{}, ErrNamespace
	}
	h, err := netlink.NewHandleAt(netns.NsHandle(f.Fd()), unix.NETLINK_ROUTE)
	if err != nil {
		return Namespace{}, err
	}
	defer h.Close()
	_ = h.SetSocketTimeout(time.Second)
	ns := read(name, h, "")
	ns.Sysctls = map[string]string{}
	paths := append([]string(nil), SysctlPaths...)
	for _, l := range ns.Links {
		if validName(l.Name) {
			paths = append(paths, "net/ipv4/conf/"+l.Name+"/rp_filter", "net/ipv4/conf/"+l.Name+"/forwarding")
		}
	}
	values, err := sysctlsIn(netns.NsHandle(f.Fd()), paths)
	if err != nil {
		ns.Errors = append(ns.Errors, "sysctls: "+err.Error())
	}
	for k, v := range values {
		ns.Sysctls[k] = v
	}
	return ns, nil
}

// sysctlsIn reads /proc/sys paths inside ns on a dedicated, locked OS
// thread. If the thread cannot return to its own namespace it stays
// locked, so Go retires it with the goroutine instead of reusing it.
func sysctlsIn(ns netns.NsHandle, paths []string) (map[string]string, error) {
	type result struct {
		values map[string]string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			runtime.UnlockOSThread()
			done <- result{err: err}
			return
		}
		defer orig.Close()
		if err := netns.Set(ns); err != nil {
			runtime.UnlockOSThread()
			done <- result{err: err}
			return
		}
		values := map[string]string{}
		for _, p := range paths {
			if b, err := os.ReadFile(filepath.Join("/proc/sys", p)); err == nil {
				values[p] = strings.Join(strings.Fields(string(b)), " ")
			}
		}
		if netns.Set(orig) == nil {
			runtime.UnlockOSThread()
		}
		done <- result{values: values}
	}()
	r := <-done
	return r.values, r.err
}
