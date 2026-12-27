// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// With the build rows applied, a build's container reaches its own gateway's
// resolver port and nothing else of the node or of another build. Without the
// rows it reaches both, so the rows are what closes them. Run in a namespace
// of its own: SFC_KERNEL_HOST_NETNS=$(readlink /proc/self/ns/net) unshare -n.
func TestRealBuildNetworksAreClosedByTheirRows(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	if current, err := os.Readlink("/proc/self/ns/net"); err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host mutation", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	run := func(args ...string) string {
		t.Helper()
		raw, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatal(strings.Join(args, " "), err, string(raw))
		}
		return string(raw)
	}
	run("ip", "link", "set", "lo", "up")
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	owner := strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)
	spec := IsolationSpec{Schema: 1, Owner: owner}
	var sources []netip.Addr
	var spaces []string
	for i, tenant := range []string{"one", "two"} {
		job := sha256.Sum256([]byte(tenant))
		prefix := netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 18, 0, byte(8 * i)}), 29)
		device := "md" + hex.EncodeToString(job[:6])
		ns := "build-" + tenant + "-" + hex.EncodeToString(job[6:9])
		gateway, source := prefix.Addr().Next(), prefix.Addr().Next().Next()
		run("ip", "netns", "add", ns)
		t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", ns).Run() })
		run("ip", "link", "add", device, "type", "bridge")
		run("ip", "addr", "add", gateway.String()+"/29", "dev", device)
		run("ip", "link", "set", device, "up")
		run("ip", "link", "add", "v"+tenant, "type", "veth", "peer", "name", "eth0", "netns", ns)
		run("ip", "link", "set", "v"+tenant, "master", device, "up")
		run("ip", "-n", ns, "addr", "add", source.String()+"/29", "dev", "eth0")
		run("ip", "-n", ns, "link", "set", "eth0", "up")
		run("ip", "-n", ns, "route", "add", "default", "via", gateway.String())
		spec.Prefixes = append(spec.Prefixes, TenantPrefix{Tenant: tenant, Prefix: prefix})
		spec.Bridges = append(spec.Bridges, IsolationBridge{Tenant: tenant, Device: device, Managed: true, Sealed: true, Prefixes: []netip.Prefix{prefix}, Network: []netip.Prefix{prefix}})
		sources, spaces = append(sources, source), append(spaces, ns)
	}
	// The node's own port and the other build's port.
	listen := func(ns string, at netip.Addr, port string) {
		t.Helper()
		var cmd *exec.Cmd
		script := "import socket,sys\ns=socket.socket()\ns.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)\ns.bind((sys.argv[1],int(sys.argv[2])))\ns.listen(32)\nprint('ready',flush=True)\nwhile True: s.accept()[0].close()\n"
		if ns == "" {
			cmd = exec.CommandContext(ctx, "python3", "-I", "-c", script, at.String(), port)
		} else {
			cmd = exec.CommandContext(ctx, "ip", "netns", "exec", ns, "python3", "-I", "-c", script, at.String(), port)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		if _, err := out.Read(make([]byte, 6)); err != nil {
			t.Fatal(err)
		}
	}
	listen("", netip.MustParseAddr("0.0.0.0"), "7443")
	listen("", netip.MustParseAddr("0.0.0.0"), "53")
	run("ip", "link", "add", "lan0", "type", "veth", "peer", "name", "lan1")
	run("ip", "link", "set", "lan1", "up")
	run("ip", "addr", "add", "192.168.77.1/24", "dev", "lan0")
	run("ip", "link", "set", "lan0", "up")
	listen(spaces[1], sources[1], "8080")
	reaches := func(address string) bool {
		t.Helper()
		script := "import socket,sys\nsocket.create_connection((sys.argv[1],int(sys.argv[2])),1).close()\n"
		h, p, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}
		return exec.CommandContext(ctx, "ip", "netns", "exec", spaces[0], "python3", "-I", "-c", script, h, p).Run() == nil
	}
	gateway := sources[0].Prev().String()
	closed := []string{gateway + ":7443", "192.168.77.1:7443", "192.168.77.1:53", sources[1].Prev().String() + ":7443", sources[1].String() + ":8080"}
	for _, address := range closed {
		if !reaches(address) {
			t.Fatal("the fixture does not connect without the rows:", address)
		}
	}
	spec, err := NormalizeIsolation(spec)
	if err != nil {
		t.Fatal(err)
	}
	// The same spec without the seal is another table: it is not taken as
	// the sealed one, and applying the sealed one rewrites it.
	unsealed := spec
	unsealed.Bridges = slices.Clone(spec.Bridges)
	for i := range unsealed.Bridges {
		unsealed.Bridges[i].Sealed = false
	}
	if err := ApplyIsolation(ctx, nil, unsealed, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveIsolation(context.Background(), spec) })
	if !reaches(gateway + ":7443") {
		t.Fatal("without the seal the node's port behind the own gateway is open; the fixture is wrong")
	}
	if present, err := InspectIsolation(spec); present && err == nil {
		t.Fatal("a table without the seal reads back as the sealed one")
	}
	if err := ApplyIsolation(ctx, &unsealed, spec, false); err != nil {
		t.Fatal(err)
	}
	if present, err := InspectIsolation(spec); !present || err != nil {
		t.Fatal("the sealed table does not read back", err)
	}
	for _, address := range closed {
		if reaches(address) {
			t.Error("a build reaches", address)
		}
	}
	if !reaches(gateway + ":53") {
		t.Error("a build does not reach its resolver")
	}
}
