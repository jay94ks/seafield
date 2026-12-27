// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// A container started again by a control has its routes when the start
// returns, without waiting for the next pass.
func TestControlledStartSetsTheTaskRoutes(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	holder := exec.Command("sleep", "60")
	holder.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
	if err := holder.Start(); err != nil {
		t.Skip("no network namespace:", err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	sandbox := fmt.Sprintf("/proc/%d/ns/net", holder.Process.Pid)
	ns, err := netns.GetFromPath(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	link := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "eth0"}, PeerName: "eth1"}
	if err = h.LinkAdd(link); err != nil {
		t.Skip("no veth link:", err)
	}
	address := &netlink.Addr{IPNet: &net.IPNet{IP: net.IP{192, 0, 2, 2}, Mask: net.CIDRMask(24, 32)}}
	if err = h.AddrAdd(link, address); err != nil {
		t.Fatal(err)
	}
	if peer, e := h.LinkByName("eth1"); e != nil || h.LinkSetUp(peer) != nil {
		t.Fatal("peer", e)
	}
	if err = h.LinkSetUp(link); err != nil {
		t.Fatal(err)
	}

	f := makeStartFixture(t)
	owner := strings.Repeat("a", 64)
	f.engine.Owner = "cluster/" + owner
	f.spec.Node = f.engine.Owner
	f.spec.Routes = []ContainerRoute{{Destination: netip.MustParsePrefix("198.51.100.0/24"), Gateway: netip.MustParseAddr("192.0.2.1")}}
	f.bridge.lease.Spec = network.BridgeSpec{Schema: 1, Pools: []network.Pool{{Prefix: netip.MustParsePrefix("192.0.2.0/24"), Gateway: netip.MustParseAddr("192.0.2.1")}}}
	raw, _ := json.Marshal(f.spec)
	f.op.Target.Spec = string(raw)
	id, err := f.engine.Identity("container", "task", f.op.Target)
	if err != nil {
		t.Fatal(err)
	}
	f.native.Name, f.native.Config.Labels = "/"+id.Name, id.Labels
	started := "2026-11-24T00:00:00Z"
	f.native.State = &container.State{Status: container.StateExited, StartedAt: started}
	f.native.NetworkSettings.SandboxID, f.native.NetworkSettings.SandboxKey = "sandbox", sandbox
	m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err = m.Desired("task", 1, 1, &f.spec, 8); err != nil {
		t.Fatal(err)
	}
	if err = m.journal.Step(context.Background(), "task", readProbeAppliedFixture{}); err != nil {
		t.Fatal(err)
	}
	f.onStart = func() error {
		f.native.State.Running, f.native.State.Status, f.native.State.Pid = true, container.StateRunning, holder.Process.Pid
		return nil
	}
	m.driver.Authority = func(context.Context, string, reconcile.Operation) error { return nil }
	digest := sha256.Sum256([]byte("start"))
	target := contract.Target{Service: "debug", TaskKey: "task", NativeID: f.native.ID, Owner: owner, OwnerBoot: strings.Repeat("b", 64), Generation: 1, Revision: 1, StartedAt: started}
	control, err := checker.NewRequestedContainerControl(strings.Repeat("c", 64), digest, target, checker.StartContainer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = m.ControlContainerAction(ctx, control, true, func(next checker.ContainerControl) error { control = next; return nil }, func(context.Context) error { return nil })
	if f.starts != 1 {
		t.Fatal("starts", f.starts, control.Phase, err)
	}
	routes, err := h.RouteList(link, netlink.FAMILY_V4)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		if r.Dst != nil && r.Dst.String() == "198.51.100.0/24" {
			return
		}
	}
	t.Fatal("the started container has no route", routes)
}
