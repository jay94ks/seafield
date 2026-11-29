// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/enginedebug"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

const engineDebugTimeout = 10 * time.Second

// engineLevel is the level sfcd asks sfed to log at (purpose 40
// log-level): debug when node.yaml diagnostics.debug names engine, else ""
// (back to sfed's own daemon.json level). Debug is never raised remotely
// (devel/design/diagnostics.md).
func engineLevel() string {
	if g := logsub.Default(); g != nil && g.Levels.Debug(logsub.Engine) {
		return "debug"
	}
	return ""
}

// setEngineLevel sends the level to the engine on s. A fresh sfed is at its
// configured level, but sfcd may have restarted with engine debug just
// dropped from node.yaml, so it is sent on every connect too.
func (r *Runtime) setEngineLevel(ctx context.Context, s *sfcp.EngineSession, level string) error {
	ctx, cancel := context.WithTimeout(ctx, engineDebugTimeout)
	defer cancel()
	q := enginedebug.SetLogLevel{Request: engineRequest("log-level"), Level: level}
	f, _, err := engineRequestFrame(sfcp.EngineDebug, q)
	if err != nil {
		return err
	}
	reply, err := s.Call(ctx, f, sfcp.CallOptions{CloseWrite: true})
	if err != nil {
		return err
	}
	if len(reply.Fields) != 1 {
		return errors.New("engine log-level: bad answer")
	}
	var a enginedebug.LogLevelSet
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return err
	}
	if err = checkEngineReply(a.Reply, q.OpID); err != nil {
		return err
	}
	logsub.For(logsub.Engine).Info("engine: log level set", "engine_level", a.Level, "configured", a.Configured)
	return nil
}

// sendEngineLevel sends the current level to the connected engine, if any.
func (r *Runtime) sendEngineLevel(s *sfcp.EngineSession) {
	if s == nil {
		var ok bool
		if s, ok = r.Mesh.Engine(); !ok {
			return
		}
	}
	if err := r.setEngineLevel(r.ctx, s, engineLevel()); err != nil && r.ctx.Err() == nil {
		logsub.For(logsub.Engine).Warn("engine: could not set the engine log level", "err", err)
	}
}

// followEngineLevel sends the level again after each node.yaml reload.
func (r *Runtime) followEngineLevel(levels *logsub.Levels) {
	changed := levels.Changed()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-changed:
			// Take the next channel first, so a reload during the send is
			// not missed.
			changed = levels.Changed()
			r.sendEngineLevel(nil)
		}
	}
}
