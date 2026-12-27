// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logstore"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

// Purpose 33 bulk and 34 ack, as the engine answers them
// (seafield/docs/sfcd-socket.md "op 구조체").
type (
	engineLogBulk struct {
		engine.Request
		Container string
		After     uint64
		MaxBytes  int
	}
	engineLogBulkReply struct {
		engine.Reply
		Count       int
		First, Last uint64
		Gap         *engine.EventsRange
		Live        bool
		Size        int
	}
	engineLogAck struct {
		engine.Request
		Container string
		Upto      uint64
	}
	engineLogStatsReply struct {
		engine.Reply
		Since time.Time
		Size  int
	}
	// engineLogStats are the numbers of one open queue, see op "stats".
	// Busy fills only Container and Limit.
	engineLogStats struct {
		Container                   string
		Busy                        bool
		Bytes, Limit                int64
		First, Last, Acked, Dropped uint64
	}
)

const engineLogTimeout = time.Minute

// engineLogs is logstore.Engine over the current engine session.
type engineLogs struct{ r *Runtime }

func (e engineLogs) session() (*sfcp.EngineSession, error) {
	if e.r.Mesh == nil {
		return nil, errors.New("no transport")
	}
	s, ok := e.r.Mesh.Engine()
	if !ok {
		return nil, errors.New("engine is not connected")
	}
	return s, nil
}

// sfcdBoot is this sfcd's BootID on the engine socket; it changes on every start.
var sfcdBoot = randomHex(8)

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func engineRequest(op string) engine.Request {
	return engine.Request{Schema: 1, Op: op, OpID: op + ":" + randomHex(16), BootID: sfcdBoot}
}

func engineRequestFrame(p sfcp.Purpose, v any) (sfcp.Frame, []byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return sfcp.Frame{}, nil, err
	}
	return sfcp.Frame{Purpose: p, Kind: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: body}}}, body, nil
}

func checkEngineReply(r engine.Reply, opID string) error {
	switch {
	case r.Schema != 1 || r.OpID != opID:
		return errors.New("engine answer does not match the request")
	case r.Result != engine.OpsApplied:
		return fmt.Errorf("engine answered %s %s", r.Result, r.Reason)
	}
	return nil
}

func (e engineLogs) Bulk(ctx context.Context, container string, after uint64, maxBytes int) (logstore.Bulk, error) {
	s, err := e.session()
	if err != nil {
		return logstore.Bulk{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, engineLogTimeout)
	defer cancel()
	q := engineLogBulk{Request: engineRequest("bulk"), Container: container, After: after, MaxBytes: maxBytes}
	f, body, err := engineRequestFrame(sfcp.EngineLog, q)
	if err != nil {
		return logstore.Bulk{}, err
	}
	st, err := s.Open(ctx)
	if err != nil {
		return logstore.Bulk{}, err
	}
	defer st.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	if err = st.WriteFrame(f); err != nil {
		return logstore.Bulk{}, err
	}
	_ = st.Close() // FIN: the request is complete
	return readLogBulk(st, body, q.OpID)
}

// readLogBulk reads a bulk answer and its kind 4 chunks up to FIN: each chunk
// continues at the body's length and carries the request digest.
func readLogBulk(st interface {
	ReadFrame(int) (sfcp.Frame, error)
}, request []byte, opID string) (logstore.Bulk, error) {
	reply, err := st.ReadFrame(sfcp.MaxBody)
	if err != nil || reply.Kind != 2 || len(reply.Fields) != 1 {
		return logstore.Bulk{}, errors.Join(errors.New("engine log bulk: bad answer"), err)
	}
	var a engineLogBulkReply
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return logstore.Bulk{}, err
	}
	if err = checkEngineReply(a.Reply, opID); err != nil {
		return logstore.Bulk{}, err
	}
	if a.Size < 0 || a.Size > 64<<20 {
		return logstore.Bulk{}, errors.New("engine log bulk: bad size")
	}
	body, err := readEngineChunks(st, request, a.Size)
	if err != nil {
		return logstore.Bulk{}, fmt.Errorf("engine log bulk: %w", err)
	}
	return logstore.Bulk{Count: a.Count, First: a.First, Last: a.Last, Body: body}, nil
}

// readEngineChunks reads the kind 4 chunks of an answer up to FIN.
func readEngineChunks(st interface {
	ReadFrame(int) (sfcp.Frame, error)
}, request []byte, size int) ([]byte, error) {
	header := sha256.Sum256(request)
	body := make([]byte, 0, size)
	for {
		c, err := st.ReadFrame(sfcp.MaxBody)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if c.Kind != 4 || len(c.Fields) != 3 || len(c.Fields[0].Value) != 8 || binary.LittleEndian.Uint64(c.Fields[0].Value) != uint64(len(body)) || string(c.Fields[2].Value) != string(header[:]) || len(body)+len(c.Fields[1].Value) > size {
			return nil, errors.New("bad chunk")
		}
		body = append(body, c.Fields[1].Value...)
	}
	if len(body) != size {
		return nil, errors.New("short body")
	}
	return body, nil
}

// errStatsUnknown is an engine that does not know the op "stats".
var errStatsUnknown = errors.New("the engine does not report its log queues")

// maxLogStats bounds the answer of op "stats".
const maxLogStats = 8 << 20

// Stats asks the engine for the numbers of its open log queues, and since
// when it counts.
func (e engineLogs) Stats(ctx context.Context) (time.Time, []engineLogStats, error) {
	s, err := e.session()
	if err != nil {
		return time.Time{}, nil, err
	}
	q := engineRequest("stats")
	f, body, err := engineRequestFrame(sfcp.EngineLog, q)
	if err != nil {
		return time.Time{}, nil, err
	}
	st, err := s.Open(ctx)
	if err != nil {
		return time.Time{}, nil, err
	}
	defer st.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	if err = st.WriteFrame(f); err != nil {
		return time.Time{}, nil, err
	}
	_ = st.Close() // FIN: the request is complete
	return readLogStats(st, body, q.OpID)
}

func readLogStats(st interface {
	ReadFrame(int) (sfcp.Frame, error)
}, request []byte, opID string) (time.Time, []engineLogStats, error) {
	fail := func(err error) (time.Time, []engineLogStats, error) {
		return time.Time{}, nil, fmt.Errorf("engine log stats: %w", err)
	}
	reply, err := st.ReadFrame(sfcp.MaxBody)
	if err != nil || reply.Kind != 2 || len(reply.Fields) != 1 {
		return fail(errors.Join(errors.New("bad answer"), err))
	}
	var a engineLogStatsReply
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return fail(err)
	}
	// The request has no arguments of its own, so "invalid" is an engine
	// that does not know the op.
	if a.Schema == 1 && a.OpID == opID && a.Result == engine.OpsNotApplied && a.Reason == "invalid" {
		return time.Time{}, nil, errStatsUnknown
	}
	if err = checkEngineReply(a.Reply, opID); err != nil {
		return fail(err)
	}
	if a.Size < 0 || a.Size > maxLogStats {
		return fail(errors.New("bad size"))
	}
	data, err := readEngineChunks(st, request, a.Size)
	if err != nil {
		return fail(err)
	}
	var out []engineLogStats
	if err = json.Unmarshal(data, &out); err != nil {
		return fail(err)
	}
	return a.Since, out, nil
}

func (e engineLogs) Ack(ctx context.Context, container string, upto uint64) error {
	s, err := e.session()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, engineLogTimeout)
	defer cancel()
	q := engineLogAck{Request: engineRequest("ack"), Container: container, Upto: upto}
	f, _, err := engineRequestFrame(sfcp.EngineLogAck, q)
	if err != nil {
		return err
	}
	reply, err := s.Call(ctx, f, sfcp.CallOptions{CloseWrite: true})
	if err != nil {
		return err
	}
	if len(reply.Fields) != 1 {
		return errors.New("engine log ack: bad answer")
	}
	var a engine.Reply
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return err
	}
	return checkEngineReply(a, q.OpID)
}

// logMeta names a container's log from its sfc labels: workload keys are
// workload/<kind>/<tenant>/<app>/<name>.
func logMeta(id string, attrs map[string]string) logstore.Meta {
	key := attrs["org.sfc.key"]
	m := logstore.Meta{Container: id, Name: strings.TrimPrefix(attrs["name"], "/"), Key: key}
	if tenant, app, instance, err := deployment.TaskFromKey(key); err == nil {
		m.Tenant, m.App, m.Service = tenant, app, instance.Service
	}
	return m
}

// engineLogHandler moves each container's log from the engine queue into
// the store when the engine says lines are waiting (seafield.logs), and
// takes every queue once after an engine reboot or a feed gap.
func (r *Runtime) engineLogHandler() engine.EventsHandler {
	e := engineLogs{r: r}
	return engine.EventsHandler{
		Name: "logs",
		Wants: func(m events.Message) bool {
			return m.Type == events.ContainerEventType && (m.Action == "seafield.logs" || m.Action == events.ActionDestroy)
		},
		Handle: func(ctx context.Context, rec engine.EventsRecord) error {
			if r.logs == nil {
				return nil
			}
			if rec.Event.Action == events.ActionDestroy {
				// The container is gone; its stored log stays until
				// node.yaml logs (keep, limit) removes it.
				if err := r.logs.MarkGone(rec.Event.Actor.ID, time.Now()); err != nil && !errors.Is(err, logstore.ErrNotFound) {
					return err
				}
				return nil
			}
			_, err := r.logs.Fetch(ctx, e, rec.Event.Actor.ID, logMeta(rec.Event.Actor.ID, rec.Event.Actor.Attributes))
			return err
		},
		Rescan: func(ctx context.Context) error {
			if r.logs == nil || r.docker == nil {
				return nil
			}
			listed, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", "org.sfc.owner="+r.docker.Owner)})
			if err != nil {
				return err
			}
			var errs []error
			for _, c := range listed.Items {
				attrs := map[string]string{"org.sfc.key": c.Labels["org.sfc.key"]}
				if len(c.Names) > 0 {
					attrs["name"] = c.Names[0]
				}
				if _, err := r.logs.Fetch(ctx, e, c.ID, logMeta(c.ID, attrs)); err != nil {
					errs = append(errs, err)
				}
			}
			// Destroy events missed while sfcd or the feed was away.
			errs = append(errs, r.markGoneLogs(ctx))
			return errors.Join(errs...)
		},
	}
}
