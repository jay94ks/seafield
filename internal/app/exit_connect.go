// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// An exit check asks the server of the target Task to connect to it. The
// question names two Tasks and a port and nothing the asker could use to name
// a host, and the target's server judges it anew from its own state.
func init() {
	defineNodeRead((*Runtime).nodeReadExitConnect, false, "exit-connect-observe")
}

type exitTaskRef = control.ExitTask

type exitConnectRequest struct {
	Schema            uint8
	Ended, Target     exitTaskRef
	Port              uint16
	ReadBytes         int
	DeadlineUnixMilli int64
}

// The fixed words a script sees when its question is not answered.
const (
	exitRefusedAsker   = "not the server of the ended container"
	exitRefusedCheck   = "the ended container has no exit check"
	exitRefusedPolicy  = "the tenant may not connect from an exit check"
	exitRefusedTenant  = "the target belongs to another tenant"
	exitRefusedNetwork = "no shared network"
	exitNotReady       = "the target is not ready"
	exitBusy           = "the server is busy"
)

type exitConnectReply struct {
	Refused string `json:",omitempty"`
	Result  contract.TCPResult
}

func judgeExitConnect(f control.ExitConnectFacts) string {
	switch {
	case !f.SameTenant:
		return exitRefusedTenant
	case !f.AskerHoldsEnded:
		return exitRefusedAsker
	case !f.EndedCurrent:
		return exitNotReady
	case !f.ExitCheck:
		return exitRefusedCheck
	case !f.Capability:
		return exitRefusedPolicy
	case !f.Shared:
		return exitRefusedNetwork
	case !f.TargetHere || !f.TargetCurrent:
		return exitNotReady
	}
	return ""
}

const (
	exitConnectPerAsker = 4
	exitConnectPerNode  = 16
)

// exitConnects bounds the questions this server answers at once.
type exitConnects struct {
	mu    sync.Mutex
	total int
	by    map[[32]byte]int
}

func (c *exitConnects) enter(asker [32]byte) (func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total >= exitConnectPerNode || c.by[asker] >= exitConnectPerAsker {
		return nil, false
	}
	if c.by == nil {
		c.by = map[[32]byte]int{}
	}
	c.total++
	c.by[asker]++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.total--
		if c.by[asker]--; c.by[asker] == 0 {
			delete(c.by, asker)
		}
	}, true
}

// behind reports a state that does not yet hold what the question names.
func exitStateBehind(s state.State, q exitConnectRequest) bool {
	return s.Object(q.Ended.Key).Generation < q.Ended.Generation || s.Object(q.Target.Key).Generation < q.Target.Generation
}

// answerExitConnect is the target server's whole answer to asker.
func (r *Runtime) answerExitConnect(ctx context.Context, asker [32]byte, v cluster.View, q exitConnectRequest) (exitConnectReply, error) {
	if q.Schema != 1 || q.Port == 0 || q.ReadBytes < 0 || q.ReadBytes > 1<<20 || q.DeadlineUnixMilli <= 0 {
		return exitConnectReply{}, sfcp.ErrAdmission
	}
	leave, ok := r.exitConnects.enter(asker)
	if !ok {
		return exitConnectReply{Refused: exitBusy}, nil
	}
	defer leave()
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(min(q.DeadlineUnixMilli, time.Now().Add(30*time.Second).UnixMilli())))
	defer cancel()
	// A state behind the question is waited for briefly, never taken as a yes.
	for wait := 0; wait < 10 && exitStateBehind(v.State, q); wait++ {
		select {
		case <-ctx.Done():
			return exitConnectReply{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		next, err := r.Engine().Read(ctx, false)
		if err != nil {
			return exitConnectReply{}, err
		}
		v = next
	}
	facts, err := r.controlPolicy.ExitConnectFacts(v.State, asker, r.commandIdentity().Public, q.Ended, q.Target, q.ReadBytes)
	if err != nil {
		return exitConnectReply{}, err
	}
	refused := judgeExitConnect(facts)
	logsub.Changed(logsub.Engine, "exit-connect/"+q.Ended.Key+"/"+q.Target.Key, "exit check connect from %s to %s port %d: %s", q.Ended.Key, q.Target.Key, q.Port, cmp.Or(refused, "allowed"))
	if refused != "" {
		return exitConnectReply{Refused: refused}, nil
	}
	result, err := r.workload.ConnectTask(ctx, q.Target.Key, q.Target.Generation, facts.TargetRevision, contract.TCPProbe{Port: q.Port, ReadBytes: q.ReadBytes})
	if err != nil {
		logsub.Changed(logsub.Engine, "exit-connect-io/"+q.Target.Key, "exit check connect to %s port %d: %v", q.Target.Key, q.Port, err)
		return exitConnectReply{Refused: exitNotReady}, nil
	}
	return exitConnectReply{Result: result}, nil
}

func (r *Runtime) nodeReadExitConnect(ctx context.Context, _, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	q, decodeErr := schema.Decode[exitConnectRequest](input)
	if err != nil || decodeErr != nil {
		return nil, sfcp.ErrAdmission
	}
	reply, err := r.answerExitConnect(ctx, caller, v, q)
	if err != nil {
		return nil, err
	}
	return json.Marshal(reply)
}

// askExitConnect has the server of the target Task connect to it. An error
// means there is no answer, never that nothing listens.
func (r *Runtime) askExitConnect(ctx context.Context, targetOwner [32]byte, q exitConnectRequest) (contract.TCPResult, error) {
	q.Schema = 1
	member, known := r.resourcePeerForKey(ctx, targetOwner)
	if !known || !member.Member {
		return contract.TCPResult{}, errors.New("the target's server is not known")
	}
	var reply exitConnectReply
	if self := r.commandIdentity().Public; [32]byte(member.Key) == self {
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return contract.TCPResult{}, err
		}
		if reply, err = r.answerExitConnect(ctx, self, v, q); err != nil {
			return contract.TCPResult{}, err
		}
	} else {
		raw, err := json.Marshal(q)
		if err != nil {
			return contract.TCPResult{}, err
		}
		answer, err := cluster.CallManagement(ctx, r.Mesh, r.commandIdentity(), r.controlPolicy.Cluster, member, cluster.ManagementRequest{Method: "exit-connect-observe", Input: raw})
		if err != nil {
			return contract.TCPResult{}, errors.New("the target's server cannot be asked")
		}
		if reply, err = schema.Decode[exitConnectReply](answer.Data); err != nil {
			return contract.TCPResult{}, err
		}
	}
	if reply.Refused != "" {
		return contract.TCPResult{}, errors.New(reply.Refused)
	}
	return reply.Result, nil
}
