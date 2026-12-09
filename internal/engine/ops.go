// SPDX-License-Identifier: Apache-2.0

package engine

// This file (formerly package engineops) is the sfcd (sfcd) side table of requests the engine
// asks over its engine-only SFCP session: purpose 35 volume, 36 network and
// 37 image (seafield/docs/sfcd-socket.md, "프레임과 본문"). A feature writes
// one function per op that takes its request struct and returns its answer
// struct; the table decodes, checks the envelope, maps errors to a Result and
// encodes. Transport, local engine mode and fd passing are the SFCP side.
// See devel/refactor/18-sfcd-structure.md 5.3.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jay94ks/seafield/internal/schema"
)

// Purpose is an engine-only SFCP purpose answered by sfcd.
type OpsPurpose uint8

const (
	OpsVolume  OpsPurpose = 35
	OpsNetwork OpsPurpose = 36
	OpsImage   OpsPurpose = 37
)

func (p OpsPurpose) valid() bool { return p == OpsVolume || p == OpsNetwork || p == OpsImage }

// Result is the outcome every answer carries.
const (
	OpsApplied    = "applied"
	OpsNotApplied = "not-applied"
	OpsUnknown    = "unknown"
)

// Reasons a not-applied answer carries.
const (
	OpsInvalid  = "invalid"
	OpsNotFound = "not-found"
	OpsConflict = "conflict"
	OpsNotOwner = "not-owner"
	OpsNotReady = "not-ready"
	OpsRefused  = "refused"
)

// Size limits of one request body and one answer body.
const (
	OpsMaxRequest = 64 << 10
	OpsMaxAnswer  = 128 << 10
	OpsMaxFds     = 4
	OpsMaxOpID    = 128 // bytes of OpID and of BootID
)

// Request is the envelope every op request embeds as its first field, so the
// op's own values sit beside it in one JSON object.
// Its fields match sfcp.EngineRequest, the head the engine socket decodes.
type Request struct {
	Schema uint8
	Op     string
	OpID   string
	BootID string
}

func (r Request) envelope() Request { return r }

// Reply is the envelope every op answer embeds as its first field. Fds
// indexes the descriptors sent with the answer frame, in order.
type Reply struct {
	Schema uint8
	OpID   string
	Result string
	Reason string `json:",omitempty"`
	Fds    []int  `json:",omitempty"`
}

func (r *Reply) reply() *Reply { return r }

// Refusal makes an op answer not-applied with Reason: the op had no effect.
// Any other error answers unknown, because the effect may have happened.
type OpsRefusal struct {
	Reason string
	Err    error
}

func (e *OpsRefusal) Error() string {
	if e.Err == nil {
		return e.Reason
	}
	return e.Reason + ": " + e.Err.Error()
}
func (e *OpsRefusal) Unwrap() error { return e.Err }

// Refuse returns a Refusal with reason; err may be nil.
func OpsRefuse(reason string, err error) error { return &OpsRefusal{Reason: reason, Err: err} }

type opsRequester interface{ envelope() Request }

// Answer is what Serve hands the engine session: the kind 2 field 1 body,
// the descriptors sent with that frame, and for a streaming op the bytes sent
// after it as kind 4 chunks on the same stream. The session closes Stream.
type OpsAnswer struct {
	Body   []byte
	Files  []*os.File
	Stream io.ReadCloser
}

// Entry is one registered op.
type OpsEntry struct {
	purpose OpsPurpose
	op      string
	serve   func(ctx context.Context, body []byte, envelope Request) OpsAnswer
}

// Op registers fn as the answer to op on purpose. Q and A embed Request and
// Reply first. Q is decoded strictly (schema.Decode). fn's files are sent with
// the answer and indexed in Reply.Fds; the table closes them on any refusal.
func OpsOp[Q opsRequester, A any, PA interface {
	*A
	reply() *Reply
}](purpose OpsPurpose, op string, fn func(ctx context.Context, q Q) (A, []*os.File, error)) OpsEntry {
	return opsEntry[Q, A, PA](purpose, op, func(ctx context.Context, q Q) (A, []*os.File, io.ReadCloser, error) {
		a, files, err := fn(ctx, q)
		return a, files, nil, err
	})
}

// StreamOp is Op for an answer followed by kind 4 chunks (image blob, log
// bulk): fn returns the answer and the body to stream after it. The table
// closes the stream on any refusal; otherwise the session sends and closes it.
func OpsStreamOp[Q opsRequester, A any, PA interface {
	*A
	reply() *Reply
}](purpose OpsPurpose, op string, fn func(ctx context.Context, q Q) (A, io.ReadCloser, error)) OpsEntry {
	return opsEntry[Q, A, PA](purpose, op, func(ctx context.Context, q Q) (A, []*os.File, io.ReadCloser, error) {
		a, stream, err := fn(ctx, q)
		return a, nil, stream, err
	})
}

func opsEntry[Q opsRequester, A any, PA interface {
	*A
	reply() *Reply
}](purpose OpsPurpose, op string, fn func(ctx context.Context, q Q) (A, []*os.File, io.ReadCloser, error)) OpsEntry {
	return OpsEntry{purpose: purpose, op: op, serve: func(ctx context.Context, body []byte, envelope Request) OpsAnswer {
		var answer A
		q, err := schema.Decode[Q](body)
		var files []*os.File
		var stream io.ReadCloser
		if err != nil || q.envelope() != envelope {
			err = OpsRefuse(OpsInvalid, err)
		} else {
			answer, files, stream, err = fn(ctx, q)
			if err == nil && len(files) > OpsMaxFds {
				err = fmt.Errorf("engineops: %d descriptors, at most %d", len(files), OpsMaxFds)
			}
		}
		if err != nil {
			opsCloseAll(files)
			files = nil
			if stream != nil {
				_ = stream.Close()
				stream = nil
			}
			var zero A
			answer = zero
		}
		r := PA(&answer).reply()
		*r = Reply{Schema: 1, OpID: envelope.OpID, Result: OpsApplied}
		for i := range files {
			r.Fds = append(r.Fds, i)
		}
		var refusal *OpsRefusal
		switch {
		case errors.As(err, &refusal) && opsValidReason(refusal.Reason):
			r.Result, r.Reason = OpsNotApplied, refusal.Reason
		case err != nil:
			r.Result = OpsUnknown
		}
		raw, merr := json.Marshal(answer)
		if merr != nil || len(raw) > OpsMaxAnswer {
			opsCloseAll(files)
			if stream != nil {
				_ = stream.Close()
			}
			var zero A
			*PA(&zero).reply() = Reply{Schema: 1, OpID: envelope.OpID, Result: OpsUnknown}
			raw, _ = json.Marshal(zero)
			return OpsAnswer{Body: raw}
		}
		return OpsAnswer{Body: raw, Files: files, Stream: stream}
	}}
}

func opsValidReason(r string) bool {
	switch r {
	case OpsInvalid, OpsNotFound, OpsConflict, OpsNotOwner, OpsNotReady, OpsRefused:
		return true
	}
	return false
}

func opsCloseAll(files []*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

// Table answers engine requests by purpose and op name.
type OpsTable struct {
	ops map[OpsPurpose]map[string]OpsEntry
}

// NewTable refuses an unknown purpose, an empty op name or an op registered twice.
func NewOpsTable(entries ...OpsEntry) (*OpsTable, error) {
	t := &OpsTable{ops: map[OpsPurpose]map[string]OpsEntry{}}
	for _, e := range entries {
		if !e.purpose.valid() || e.op == "" || len(e.op) > 64 || e.serve == nil {
			return nil, fmt.Errorf("engineops: bad entry %d/%q", e.purpose, e.op)
		}
		if t.ops[e.purpose] == nil {
			t.ops[e.purpose] = map[string]OpsEntry{}
		}
		if _, dup := t.ops[e.purpose][e.op]; dup {
			return nil, fmt.Errorf("engineops: op %d/%q registered twice", e.purpose, e.op)
		}
		t.ops[e.purpose][e.op] = e
	}
	return t, nil
}

// Each calls f for every registered op, so the engine session can route
// each one here (sfcp.Transport.HandleEngine).
func (t *OpsTable) Each(f func(purpose OpsPurpose, op string)) {
	for p, ops := range t.ops {
		for op := range ops {
			f(p, op)
		}
	}
}

// Serve answers one request body (kind 1 field 1) with an answer body (kind 2
// field 1), its descriptors and any stream. It always answers; a request it
// cannot read or route is not-applied invalid with only the envelope fields.
func (t *OpsTable) Serve(ctx context.Context, purpose OpsPurpose, body []byte) OpsAnswer {
	var envelope Request
	if len(body) <= OpsMaxRequest {
		_ = json.Unmarshal(body, &envelope)
	}
	// The op is unknown here, so this answer is the bare envelope.
	refuse := func(reason string) OpsAnswer {
		raw, _ := json.Marshal(Reply{Schema: 1, OpID: envelope.OpID, Result: OpsNotApplied, Reason: reason})
		return OpsAnswer{Body: raw}
	}
	if len(body) > OpsMaxRequest || envelope.Schema != 1 || envelope.OpID == "" || len(envelope.OpID) > OpsMaxOpID || envelope.BootID == "" || len(envelope.BootID) > OpsMaxOpID {
		return refuse(OpsInvalid)
	}
	e, ok := t.ops[purpose][envelope.Op]
	if !ok {
		return refuse(OpsInvalid)
	}
	return e.serve(ctx, body, envelope)
}
