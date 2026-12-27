// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/tests/enginefake"
)

// engineCall is one kind of engine API call.
type engineCall struct {
	name  string
	match func(method, path string) bool
}

func call(name, method string, parts ...string) engineCall {
	return engineCall{name, func(m, path string) bool {
		if m != method || !strings.HasPrefix(path, parts[0]) {
			return false
		}
		return len(parts) == 1 || strings.HasSuffix(path, parts[1])
	}}
}

var (
	callCreate  = call("create", "POST", "/containers/create")
	callStart   = call("start", "POST", "/containers/", "/start")
	callStop    = call("stop", "POST", "/containers/", "/stop")
	callRemove  = call("remove", "DELETE", "/containers/")
	callConnect = call("connect", "POST", "/networks/", "/connect")
	callInspect = call("inspect", "GET", "/containers/", "/json")
	callVolume  = call("volume", "POST", "/volumes/create")
)

// once injects what into the first call of kind on a server that runs tasks,
// after an earlier call of arm when arm is given, and tells hit. With service
// only a call for a container that service has now counts.
func (p *prod) once(kind engineCall, arm *engineCall, service string, what enginefake.Fault, hit func(node int)) *atomic.Bool {
	var armed, fired atomic.Bool
	armed.Store(arm == nil)
	for _, i := range []int{1, 2} {
		var of []string
		if service != "" {
			of = p.c.Nodes[i].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service})
		}
		p.c.Nodes[i].Engine.SetFault(func(method, path string) enginefake.Fault {
			if arm != nil && arm.match(method, path) {
				armed.Store(true)
				return enginefake.NoFault
			}
			if service != "" && !slices.ContainsFunc(of, func(id string) bool { return strings.Contains(path, id) }) {
				return enginefake.NoFault
			}
			if !armed.Load() || !kind.match(method, path) || !fired.CompareAndSwap(false, true) {
				return enginefake.NoFault
			}
			p.t.Logf("FAULT on node %d: %s %s", i, method, path)
			if hit != nil {
				hit(i)
			}
			return what
		})
	}
	return &fired
}

// faultCase is one run with exactly one thing going wrong.
type faultCase struct {
	name string
	kind engineCall
	arm  *engineCall
	what enginefake.Fault
	// service, when set, is whose container the call must be for.
	service string
	// down faults the removal of a deployed app instead of its first deploy.
	down bool
	// move changes the leader, restart restarts the task's sfcd, both when the
	// call is made.
	move, restart bool
}

func faultCases() []faultCase {
	var out []faultCase
	for _, k := range []engineCall{callCreate, callStart, callConnect, callInspect, callVolume} {
		out = append(out, faultCase{name: k.name + "-fails", kind: k, what: enginefake.FailBefore},
			faultCase{name: k.name + "-reply-lost", kind: k, what: enginefake.LoseReply})
	}
	for _, k := range []engineCall{callStop, callRemove} {
		out = append(out, faultCase{name: k.name + "-fails", kind: k, what: enginefake.FailBefore, down: true},
			faultCase{name: k.name + "-reply-lost", kind: k, what: enginefake.LoseReply, down: true})
	}
	// The container of a service with a volume is stopped by the volume's own
	// records, not by the Task's.
	out = append(out, faultCase{name: "stop-with-volume-fails", kind: callStop, service: "scheduler", what: enginefake.FailBefore, down: true},
		faultCase{name: "stop-with-volume-reply-lost", kind: callStop, service: "scheduler", what: enginefake.LoseReply, down: true})
	out = append(out, faultCase{name: "check-after-create-fails", kind: callInspect, arm: &callCreate, what: enginefake.FailBefore})
	for _, k := range []engineCall{callCreate, callStart, callConnect} {
		out = append(out, faultCase{name: "leader-change-at-" + k.name, kind: k, move: true},
			faultCase{name: "sfcd-restart-at-" + k.name, kind: k, restart: true})
	}
	return out
}

// TestDeployFaults runs the production-shaped app once per fault. Every run
// must end Succeeded, or Failed and then be repaired by one more deploy. Run
// one with -run 'TestDeployFaults/create-fails'.
func TestDeployFaults(t *testing.T) {
	if os.Getenv("SFC_DEPLOY_FAULTS") == "" {
		t.Skip("set SFC_DEPLOY_FAULTS to run the deploy fault tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	for _, fc := range faultCases() {
		t.Run(fc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			p := newProd(t, ctx)
			version := shape{Image: "a"}
			if fc.down {
				if got := p.deploy("first", version, deployLimit); got != "first Succeeded" {
					t.Fatal(got)
				}
			}
			var want atomic.Int32
			fired := p.once(fc.kind, fc.arm, fc.service, fc.what, func(node int) { want.Store(int32(node)) })
			p.tick = func() {
				node := int(want.Swap(0))
				switch {
				case node == 0:
				case fc.move:
					peer := p.c.Peer(node)
					t.Log("leader to node", node, p.c.Nodes[0].Runtime.Engine().TransferLeadership(ctx, p.c.Nodes[node].ID, peer.Endpoint))
				case fc.restart:
					if err := p.c.RestartDaemon(node); err != nil {
						t.Fatal(err)
					}
				}
			}
			if fc.down {
				p.down("down")
				// The app is gone; one more deploy must work.
				if got := p.deploy("again", version, deployLimit); got != "again Succeeded" {
					p.report()
					t.Fatal("after down: ", got)
				}
			} else {
				got := p.deploy("first", version, deployLimit)
				p.leadFromFirst(ctx)
				switch got {
				case "first Succeeded":
				case "first Failed":
					p.report()
					if got = p.deploy("repair", version, deployLimit); got != "repair Succeeded" {
						p.report()
						t.Fatal("not repaired: ", got)
					}
				default:
					p.report()
					t.Fatal("no end: ", got)
				}
			}
			if !fired.Load() {
				t.Skip("no such call was made")
			}
			p.answersAll("end")
		})
	}
}

// leadFromFirst hands the leadership back to node 0, which the harness writes
// through.
func (p *prod) leadFromFirst(ctx context.Context) {
	p.t.Helper()
	for i := 1; i < len(p.c.Nodes); i++ {
		if p.c.Nodes[i].Runtime == nil {
			continue
		}
		engine := p.c.Nodes[i].Runtime.Engine()
		if _, err := engine.Read(ctx, true); err != nil {
			continue
		}
		if err := engine.TransferLeadership(ctx, p.c.Nodes[0].ID, p.c.Peer(0).Endpoint); err != nil {
			p.t.Fatal("leadership back to node 0: ", err)
		}
		time.Sleep(2 * time.Second)
		return
	}
}
