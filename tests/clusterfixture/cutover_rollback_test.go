// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/config"
)

// A switched new cluster removes the old one's TUNs, and the old sfcd, started
// again, makes them again and traffic passes between the two servers. The old
// sfcd is stopped once normally and once killed. SFC_CUTOVER_OLD and
// SFC_CUTOVER_NEW are as in TestCutoverRehearsal.
func TestCutoverTunnelsRollback(t *testing.T) {
	oldDir, newDir := os.Getenv("SFC_CUTOVER_OLD"), os.Getenv("SFC_CUTOVER_NEW")
	if oldDir == "" || newDir == "" {
		t.Skip("set SFC_CUTOVER_OLD and SFC_CUTOVER_NEW to the directories of the two builds")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	if !AsEngine(t) {
		return
	}
	for _, how := range []string{"stop", "kill"} {
		t.Run(how, func(t *testing.T) { tunnelsRollback(t, oldDir, newDir, how == "kill") })
	}
}

func tunnelsRollback(t *testing.T, oldDir, newDir string, kill bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := NewServers(t, ctx, "node-a", "node-b")
	// The fake engine does not turn forwarding on, as the real one does.
	for _, n := range s.All {
		if out, err := n.Command("sh", "-c", "echo 1 > /proc/sys/net/ipv4/ip_forward").CombinedOutput(); err != nil {
			t.Fatal(n.Name, err, string(out))
		}
	}
	old := s.CLI("old", filepath.Join(oldDir, "sfcli"))
	oldNodes := startCluster(t, s, old, "old", filepath.Join(oldDir, "sfcd"), 7443, nil)

	var image dockerspec.DockerOCIImage
	image.Config.User, image.Config.Cmd, image.Config.Env = "10001:10001", []string{"/web"}, []string{"PATH=/usr/bin"}
	for _, n := range s.All {
		n.Engine.AddImage(image, webImage)
		n.Engine.Publish(image, webImage)
	}
	file := func(name, content string) string {
		path := filepath.Join(old.home, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(args ...string) {
		t.Helper()
		waitFor(t, s, strings.Join(args, " "), func() error {
			_, err := old.Try(append(args, "-y")...)
			return err
		})
	}
	run("tenant", "create", "shop", "--nodes", "node-a,node-b")
	run("context", "set", "old", "--tenant", "shop")
	for _, node := range []string{"node-a", "node-b"} {
		run("node", "quota", "set", node, "--cpu", "2", "--memory", "1GiB", "--networks", "2", "--consumers", "128", "--packet-queue", "64", "--packet-queue-bytes", "1MiB")
		run("tenant", "quota", "set", "shop", node, "--cpu", "2", "--memory", "1GiB", "--consumers", "96")
	}
	run("network", "create", "-f", file("lan.yaml", "version: 1\nname: lan\nmembers:\n  node-a: {subnet: 10.199.1.0/24}\n  node-b: {subnet: 10.199.2.0/24}\n"))
	app := "name: web\nservices:\n"
	for _, v := range [][2]string{{"a", "10.199.1.10"}, {"b", "10.199.2.10"}} {
		app += "  web-" + v[0] + ":\n    image: " + webImage + "\n    command: [/web]\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {ipv4_address: " + v[1] + "}}\n    x-sfc: {node: node-" + v[0] + ", ready: {http: /readyz, port: 8080}}\n"
	}
	run("app", "deploy", "-f", file("app.yaml", app+"networks:\n  app: {external: true, name: lan}\n"), "--no-wait", "--force")
	for i, name := range []string{"web-a", "web-b"} {
		node := s.All[i]
		waitFor(t, s, "the container of "+name, func() error {
			refs := node.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + name})
			if len(refs) != 1 {
				out, _ := old.Try("app", "show", "web")
				return fmt.Errorf("no container yet\n%s", out)
			}
			stop, err := node.Engine.Serve(refs[0], ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("hello")) }))
			if err == nil {
				t.Cleanup(stop)
			}
			return err
		})
	}

	// From node-b's container to node-a's.
	talks := func(what string) {
		t.Helper()
		start := time.Now()
		waitFor(t, s, what, func() error {
			e := s.All[1].Engine
			refs := e.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web-b"})
			if len(refs) != 1 || e.Namespace(refs[0]) == "" {
				return fmt.Errorf("node-b has no running container: %v", refs)
			}
			out, err := exec.Command("nsenter", "--net="+e.Namespace(refs[0]), "curl", "-s", "-S", "-m", "2", "http://10.199.1.10:8080/").CombinedOutput()
			if err != nil || string(out) != "hello" {
				return fmt.Errorf("%v: %s", err, out)
			}
			return nil
		})
		t.Logf("%s: after %s", what, time.Since(start).Round(time.Second/10))
	}
	talks("old cluster: node-b reaches node-a")
	before := tunnels(t, s)
	t.Log("old cluster running:\n" + before)

	// The new cluster stands by beside it.
	next := s.CLI("new", filepath.Join(newDir, "sfcli"))
	newNodes := startCluster(t, s, next, "new", filepath.Join(newDir, "sfcd"), 7444, func(*Server) func(*config.Node) {
		return func(c *config.Node) { c.Standby = true }
	})
	for _, d := range oldNodes {
		if kill {
			_ = d.cmd.Process.Signal(syscall.SIGKILL)
			_, _ = d.cmd.Process.Wait()
			d.cmd = nil
		} else {
			d.Stop()
		}
	}
	t.Log("old sfcd ended, left in the kernel:\n" + tunnels(t, s))
	start := time.Now()
	for _, d := range newNodes {
		d.Stop()
		standbyOff(t, d)
		d.Run(s)
	}
	waitFor(t, s, "the old TUNs are removed", func() error {
		for _, n := range s.All {
			if left := sfcTUNs(t, kernel(t, n)); len(left) != 0 {
				return fmt.Errorf("%s still has %d TUNs", n.Name, len(left))
			}
		}
		return nil
	})
	t.Logf("removed %s after standby went off", time.Since(start).Round(time.Second/10))
	t.Log("new cluster switched:\n" + tunnels(t, s))
	for i, d := range newNodes {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(d.Config), "state", "cutover-tunnels.json"))
		if err != nil {
			t.Fatal(s.All[i].Name, err)
		}
		t.Log(s.All[i].Name, "record:", string(raw))
	}
	for _, d := range newNodes {
		d.Stop()
	}
	// Together: one of two voters has no quorum to open its socket with.
	var started sync.WaitGroup
	for _, d := range oldNodes {
		started.Add(1)
		go func() {
			defer started.Done()
			d.Run(s)
		}()
	}
	started.Wait()
	talks("old sfcd started again: node-b reaches node-a")
	after := tunnels(t, s)
	t.Log("old cluster back:\n" + after)
	if after != before {
		t.Errorf("devices, addresses or routes differ\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// kernel opens a netlink handle in n's network namespace.
func kernel(t *testing.T, n *Server) *netlink.Handle {
	t.Helper()
	ns, err := netns.GetFromPid(n.holder.Process.Pid)
	if err != nil {
		t.Fatal(n.Name, err)
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		t.Fatal(n.Name, err)
	}
	t.Cleanup(h.Close)
	return h
}

func sfcTUNs(t *testing.T, h *netlink.Handle) []netlink.Link {
	t.Helper()
	links, err := h.LinkList()
	if err != nil {
		t.Fatal(err)
	}
	var out []netlink.Link
	for _, l := range links {
		if strings.HasPrefix(l.Attrs().Alias, "sfc-tun-1:") {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b netlink.Link) int { return strings.Compare(a.Attrs().Name, b.Attrs().Name) })
	return out
}

// tunnels is each server's sfc TUN devices with their addresses and routes,
// without interface indexes, which a new device does not keep.
func tunnels(t *testing.T, s *Servers) string {
	t.Helper()
	var b strings.Builder
	for _, n := range s.All {
		h := kernel(t, n)
		b.WriteString(n.Name + ":\n")
		for _, l := range sfcTUNs(t, h) {
			fmt.Fprintf(&b, " %s %s\n", l.Attrs().Name, l.Attrs().Alias)
			addresses, err := h.AddrList(l, netlink.FAMILY_V4)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range addresses {
				fmt.Fprintf(&b, "  addr %s\n", a.IPNet)
			}
			routes, err := h.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{LinkIndex: l.Attrs().Index, Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_TABLE)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, r := range routes {
				lines = append(lines, fmt.Sprintf("  route %s table %d proto %d metric %d", r.Dst, r.Table, r.Protocol, r.Priority))
			}
			slices.Sort(lines)
			for _, line := range lines {
				b.WriteString(line + "\n")
			}
		}
	}
	return b.String()
}
