// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/access"
	"time"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/quic-go/quic-go"
)

// PathSample is a signed sample of a current native connection budget. At is
// sampling time; Budget.ObservedAt is the original native ACK observation.
type PathSample struct {
	Schema    uint8
	Cluster   [32]byte
	From, To  Identity
	Scope     []byte
	Request   [32]byte
	MTU       int
	At        int64
	Budget    PacketBudget
	Signature []byte
}
type PathPair struct{ local, remote PathSample }

func (p PathPair) MTU() int {
	if p.local.MTU != p.remote.MTU {
		return 0
	}
	return p.local.MTU
}

func (p PathPair) Samples() (PathSample, PathSample) {
	clone := func(s PathSample) PathSample {
		s.Scope = bytes.Clone(s.Scope)
		s.Signature = bytes.Clone(s.Signature)
		return s
	}
	return clone(p.local), clone(p.remote)
}

func pathBytes(p PathSample) []byte {
	p.Signature = nil
	b, _ := json.Marshal(p)
	return append([]byte("sfc-path-sample-1\x00"), b...)
}
func pathDigest(p PathSample) [32]byte {
	b, _ := json.Marshal(p)
	return sha256.Sum256(b)
}
func validSample(p PathSample, cluster [32]byte, from, to Identity, scope []byte, mtu int, request [32]byte) bool {
	return sampleProblem(p, cluster, from, to, scope, mtu, request) == ""
}

// The smallest MTU a path may be sampled for: a direct path carries the
// network's own MTU, which is at least the IPv6 minimum; a session through a
// relay carries what the inner QUIC leaves (1123 until the inner size is fit),
// so it may be sampled lower, down to the IPv4 minimum datagram.
const (
	directPathFloor = 1280
	viaPathFloor    = 576
)

// pathFloor is the smallest MTU s may be sampled for.
func (s *Session) pathFloor() int {
	if s.via != "" {
		return viaPathFloor
	}
	return directPathFloor
}

// Limit is the largest IP packet the path carries now: the smaller of what
// each end signed. Use PathLimit for the live value.
func (p PathPair) Limit() int {
	return min(p.local.Budget.IPBytes, p.remote.Budget.IPBytes)
}

// PathLimit is the path's limit now: this end's current budget, so a path
// that shrank lowers it at once, and what the other end signed.
func (s *Session) PathLimit(p PathPair) int {
	if !s.outerPathUsable() {
		return 0
	}
	b, err := s.PacketBudget()
	if err != nil {
		return 0
	}
	return min(b.IPBytes, p.remote.Budget.IPBytes)
}

// A peer's sample may be stamped up to access.ClockSkew() ahead of
// or behind this server's clock: servers that are not exactly in sync must
// not refuse each other's samples.
// sampleProblem names the first check a path sample fails, as a fixed string
// for the server failure log; "" means the sample is valid.
func sampleProblem(p PathSample, cluster [32]byte, from, to Identity, scope []byte, mtu int, request [32]byte) string {
	return sampleProblemFloor(p, cluster, from, to, scope, mtu, request, directPathFloor)
}

func sampleProblemFloor(p PathSample, cluster [32]byte, from, to Identity, scope []byte, mtu int, request [32]byte, floor int) string {
	now := time.Now().UnixMilli()
	switch {
	case len(scope) == 0 || len(scope) > 1024 || p.Schema != 1 || p.Cluster != cluster || !bytes.Equal(p.Scope, scope) || p.Request != request:
		return "scope"
	case p.From != from || p.To != to:
		return "keys"
	case p.MTU != mtu || mtu < floor || mtu > 65535:
		return "mtu"
	case p.At <= 0:
		return "time"
	case !access.NotAheadMillis(p.At, now):
		return "future" // the sender's clock is ahead of this server's
	case !access.FreshMillis(p.At, now, 30_000):
		return "old"
	case p.Budget.Connection == [32]byte{} || p.Budget.Generation == 0 || p.Budget.ObservedAt.IsZero() || p.Budget.ObservedAt.UnixMilli() > p.At:
		return "budget-time"
	case p.Budget.IPBytes < mtu || p.Budget.FrameBytes-p.Budget.IPBytes != PacketFrameOverhead:
		return "budget-size"
	case !ed25519.Verify(ed25519.PublicKey(from[:]), pathBytes(p), p.Signature):
		return "signature"
	}
	return ""
}
func pathFrame(kind uint8, request uint64, sample PathSample) Frame {
	b, _ := json.Marshal(sample)
	h := sha256.Sum256(b)
	return Frame{Purpose: PathControl, Kind: kind, Request: request, Fields: []Field{{Tag: 1, Required: true, Value: b}, {Tag: 2, Required: true, Value: h[:]}}}
}
func readPathSample(f Frame) (PathSample, error) {
	if f.Purpose != PathControl || len(f.Fields) != 2 {
		return PathSample{}, ErrFrame
	}
	h := sha256.Sum256(f.Fields[0].Value)
	if !bytes.Equal(h[:], f.Fields[1].Value) {
		return PathSample{}, ErrFrame
	}
	return schema.Decode[PathSample](f.Fields[0].Value)
}
func (s *Session) samplePath(ctx context.Context, scope []byte, mtu int, request [32]byte) (PathSample, error) {
	if len(scope) == 0 || len(scope) > 1024 || mtu < s.pathFloor() || mtu > 65535 {
		return PathSample{}, ErrBudget
	}
	b, err := s.WaitPacketBudget(ctx, mtu)
	if err != nil {
		return PathSample{}, err
	}
	p := PathSample{Schema: 1, Cluster: s.transport.cluster, From: s.transport.LocalKey(), To: s.peer.Key, Scope: bytes.Clone(scope), Request: request, MTU: mtu, At: time.Now().UnixMilli(), Budget: b}
	p.Signature = ed25519.Sign(s.transport.self.Private, pathBytes(p))
	return p, nil
}

// OnPath authorizes the exact committed scope both before waiting for native
// discovery and before replying. A receipt is runtime evidence, not a commit.
func (t *Transport) OnPath(authorize func(context.Context, *Session, []byte, int) error, accept func(*Session, PathPair) error) error {
	if authorize == nil {
		return ErrAdmission
	}
	return t.On(PathControl, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		p, err := readPathSample(f)
		if err != nil || f.Kind != 1 {
			return pathStep("frame", ErrAdmission)
		}
		if problem := sampleProblemFloor(p, t.cluster, s.peer.Key, t.LocalKey(), p.Scope, p.MTU, [32]byte{}, s.pathFloor()); problem != "" {
			return pathStep("peer-sample-"+problem, ErrAdmission)
		}
		if err = authorize(ctx, s, p.Scope, p.MTU); err != nil {
			return pathStep("authorize", err)
		}
		reply, err := s.samplePath(ctx, p.Scope, p.MTU, pathDigest(p))
		if err != nil {
			return pathStep("local-sample", err)
		}
		if err = authorize(ctx, s, p.Scope, p.MTU); err != nil {
			return pathStep("reauthorize", err)
		}
		if err = s.Admit(f, PathControl, false); err != nil {
			return pathStep("admit", err)
		}
		pair := PathPair{local: reply, remote: p}
		if !s.PathCurrent(pair) {
			return pathStep("path-current", ErrAdmission)
		}
		if accept != nil {
			if err = accept(s, pair); err != nil {
				return pathStep("accept", err)
			}
		}
		return WriteFrame(stream, pathFrame(2, f.Request, reply))
	})
}

// pathStepError names the fixed OnPath step that failed, for the server
// failure log. It wraps the original error, so Is/As still see the cause.
type pathStepError struct {
	step string
	err  error
}

func pathStep(step string, err error) error { return pathStepError{step, err} }
func (e pathStepError) Error() string       { return "path " + e.step + ": " + e.err.Error() }
func (e pathStepError) Unwrap() error       { return e.err }

func (s *Session) ObservePath(ctx context.Context, scope []byte, mtu int) (PathPair, error) {
	p, err := s.samplePath(ctx, scope, mtu, [32]byte{})
	if err != nil {
		return PathPair{}, err
	}
	f := pathFrame(1, s.transport.NextRequest(), p)
	// The remote must currently have the same member/tunnel permission; the
	// receiving endpoint independently checks the caller's current grant.
	ack, err := s.Call(ctx, f, CallOptions{Admit: true})
	if err != nil {
		return PathPair{}, CallCause(err)
	}
	reply, err := readPathSample(ack)
	if err != nil || sampleProblemFloor(reply, s.transport.cluster, s.peer.Key, s.transport.LocalKey(), scope, mtu, pathDigest(p), s.pathFloor()) != "" {
		return PathPair{}, ErrAdmission
	}
	pair := PathPair{local: p, remote: reply}
	if !s.PathCurrent(pair) {
		return PathPair{}, ErrAdmission
	}
	return pair, nil
}

// PathCurrent fails after close, permission loss, migration or budget shrink.
// Remote changes are checked by that endpoint on its own send/admission path.
func (s *Session) PathCurrent(p PathPair) bool {
	b, err := s.PacketBudget()
	return err == nil && s.outerPathUsable() && s.Admit(Frame{Purpose: PathControl, Kind: 1}, PathControl, false) == nil && p.local.From == s.transport.LocalKey() && p.local.To == s.peer.Key && b.Connection == p.local.Budget.Connection && b.Generation == p.local.Budget.Generation && b.IPBytes >= p.local.MTU
}

// outerPathUsable says whether the path under this session works: a direct
// session is its own path; a session through a relay rides on this node's
// session with the relay, which must be there and carry the inner QUIC's
// packets (not closed, not still probing, not shrunk under the minimum). The
// inner budget is fixed, so without this the path would stay "current" while
// every packet is dropped. When the outer path recovers, the same session is
// current again; the outer state is never mixed into the signed inner budget.
// The relay's second hop cannot be seen from here: that case ends with the
// inner QUIC's own timeout.
func (s *Session) outerPathUsable() bool {
	return s.via == "" || s.local != nil || s.transport.TransitStatus(s.viaKey) == TransitUsable
}
