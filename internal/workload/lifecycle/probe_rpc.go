// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

const MaxProbeFrameBytes = 2 << 20
const MaxProbeCalls = 256

var ErrProbeRPC = errors.New("checker probe channel failed")

// ProbeCall is private script IPC, never a node RPC or a container-state fact.
// Its identity binds one call to the original check; native adapters still
// enforce current Task/tenant permission before an external effect.
type ProbeCall struct {
	Schema            uint8
	Binding           [32]byte
	Sequence          uint64
	DeadlineUnixMilli int64
	Kind              string
	HTTP              *contract.HTTPProbe       `json:",omitempty"`
	TCP               *contract.TCPProbe        `json:",omitempty"`
	Exec              *contract.ExecProbe       `json:",omitempty"`
	File              *contract.FileProbe       `json:",omitempty"`
	Dependency        *contract.DependencyProbe `json:",omitempty"`
	Resolve           *contract.ResolveProbe    `json:",omitempty"`
}

func (c ProbeCall) ID() [32]byte {
	raw, _ := json.Marshal(struct {
		Binding  [32]byte
		Sequence uint64
	}{c.Binding, c.Sequence})
	return sha256.Sum256(append([]byte("sfc-checker-probe-call-1\x00"), raw...))
}

func (c ProbeCall) Digest() [32]byte { raw, _ := json.Marshal(c); return sha256.Sum256(raw) }

// TargetService binds a typed payload to the same selected target as its
// outer native authorization header. It is not a permission check.
func (c ProbeCall) TargetService(request contract.Request) (string, error) {
	if ValidateRequest(request) != nil || !c.valid(request, c.Sequence) || c.Kind == "hello" {
		return "", ErrContract
	}
	service := ""
	switch c.Kind {
	case "healthz":
		service = c.HTTP.Service
	case "connect":
		service = c.TCP.Service
	case "exec":
		service = c.Exec.Service
	case "file":
		service = c.File.Service
	case "dependency":
		service = c.Dependency.Service
	default:
		return "", ErrContract
	}
	if service == "" && len(request.Targets) == 1 {
		service = request.Targets[0].Service
	}
	for _, target := range request.Targets {
		if target.Service == service {
			return service, nil
		}
	}
	return "", ErrReference
}

type ProbeReply struct {
	Schema     uint8
	Binding    [32]byte
	Sequence   uint64
	Kind       string
	Failed     bool
	HTTP       *contract.HTTPResult       `json:",omitempty"`
	TCP        *contract.TCPResult        `json:",omitempty"`
	Exec       *contract.ExecResult       `json:",omitempty"`
	File       *contract.FileResult       `json:",omitempty"`
	Dependency *contract.DependencyResult `json:",omitempty"`
	Resolve    *contract.ResolveResult    `json:",omitempty"`
}

type ProbeDispatch func(context.Context, ProbeCall) (ProbeReply, error)

func (c ProbeCall) valid(request contract.Request, sequence uint64) bool {
	if c.Schema != 1 || c.Binding != requestDigest(request) || c.Sequence != sequence || c.DeadlineUnixMilli <= 0 || c.DeadlineUnixMilli > request.DeadlineUnixMilli {
		return false
	}
	count := 0
	for _, present := range []bool{c.HTTP != nil, c.TCP != nil, c.Exec != nil, c.File != nil, c.Dependency != nil} {
		if present {
			count++
		}
	}
	if c.Kind == "hello" {
		return sequence == 0 && count == 0 && c.DeadlineUnixMilli == request.DeadlineUnixMilli
	}
	return sequence > 0 && sequence <= MaxProbeCalls && count == 1 && (c.Kind == "healthz" && c.HTTP != nil || c.Kind == "connect" && c.TCP != nil || c.Kind == "exec" && c.Exec != nil || c.Kind == "file" && c.File != nil || c.Kind == "dependency" && c.Dependency != nil || c.Kind == "resolve" && c.Resolve != nil)
}

func (r ProbeReply) valid(call ProbeCall) bool {
	if r.Schema != 1 || r.Binding != call.Binding || r.Sequence != call.Sequence || r.Kind != call.Kind {
		return false
	}
	count := 0
	for _, present := range []bool{r.HTTP != nil, r.TCP != nil, r.Exec != nil, r.File != nil, r.Dependency != nil, r.Resolve != nil} {
		if present {
			count++
		}
	}
	if r.Failed || call.Kind == "hello" {
		return count == 0
	}
	return count == 1 && (call.Kind == "healthz" && r.HTTP != nil || call.Kind == "connect" && r.TCP != nil || call.Kind == "exec" && r.Exec != nil || call.Kind == "file" && r.File != nil || call.Kind == "dependency" && r.Dependency != nil || call.Kind == "resolve" && r.Resolve != nil)
}

// Validate applies the same binding/shape check as the compiled Probe IPC.
// A native adapter must still validate current authority and typed values.
func (r ProbeReply) Validate(call ProbeCall) error {
	if !r.valid(call) {
		return ErrProbeRPC
	}
	return nil
}

// DispatchProbe is only typed dispatch. Pass a real GuardProbe/current native
// adapter; neither this function nor a successful reply supplies authority.
func DispatchProbe(ctx context.Context, call ProbeCall, probe contract.Probe) (ProbeReply, error) {
	r := ProbeReply{Schema: 1, Binding: call.Binding, Sequence: call.Sequence, Kind: call.Kind}
	if ctx == nil || probe == nil || ctx.Err() != nil {
		return r, ErrProbeRPC
	}
	var err error
	switch call.Kind {
	case "connect":
		if call.TCP == nil {
			return r, ErrProbeRPC
		}
		value, e := probe.Connect(ctx, *call.TCP)
		r.TCP, err = &value, e
	case "healthz":
		if call.HTTP == nil {
			return r, ErrProbeRPC
		}
		value, e := probe.Healthz(ctx, *call.HTTP)
		r.HTTP, err = &value, e
	case "exec":
		if call.Exec == nil {
			return r, ErrProbeRPC
		}
		value, e := probe.Exec(ctx, *call.Exec)
		r.Exec, err = &value, e
	case "file":
		if call.File == nil {
			return r, ErrProbeRPC
		}
		value, e := probe.File(ctx, *call.File)
		r.File, err = &value, e
	case "dependency":
		if call.Dependency == nil {
			return r, ErrProbeRPC
		}
		value, e := probe.Dependency(ctx, *call.Dependency)
		r.Dependency, err = &value, e
	case "resolve":
		resolver, ok := probe.(contract.Resolver)
		if call.Resolve == nil || !ok {
			return r, ErrProbeRPC
		}
		value, e := resolver.Resolve(ctx, *call.Resolve)
		r.Resolve, err = &value, e
	default:
		return r, ErrProbeRPC
	}
	return r, err
}
