// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/moby/moby/api/types/container"

	"github.com/jay94ks/seafield/internal/engine"
)

// Purposes 39 EngineDNS and 40 EngineDebug as sfed serves them (proposal
// devel/proposals/seafield-engine-backlog.md). The real engine is the
// reference: when it differs, this file changes.

// ringLines is how many of its own lines the fake keeps (purpose 40 logs).
const ringLines = 2000

type debugState struct {
	configured string // daemon.json log-level
	level      string
	until      time.Time
	lines      []engine.DebugLine
	seq        uint64
}

// level returns the level in force, going back to the configured one once
// the raised level's time is up. The caller holds e.mu.
func (e *Engine) level(now time.Time) string {
	d := &e.debug
	if d.configured == "" {
		d.configured, d.level = "info", "info"
	}
	if !d.until.IsZero() && !now.Before(d.until) {
		d.level, d.until = d.configured, time.Time{}
	}
	return d.level
}

// LogLevel is the engine's log level now.
func (e *Engine) LogLevel() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.level(time.Now())
}

// EngineLog adds one of the engine's own log lines to its ring when level
// is at or above the level in force, as the engine's logger does.
func (e *Engine) EngineLog(level, msg string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.engineLog(time.Now(), level, msg)
}

func (e *Engine) engineLog(now time.Time, level, msg string) {
	if rank(level) < rank(e.level(now)) {
		return
	}
	d := &e.debug
	d.seq++
	d.lines = append(d.lines, engine.DebugLine{Seq: d.seq, Time: now.UTC().Format(time.RFC3339Nano), Level: level, Msg: msg})
	if len(d.lines) > ringLines {
		d.lines = d.lines[len(d.lines)-ringLines:]
	}
}

func rank(level string) int {
	for i, l := range engine.DebugLevels {
		if l == level {
			return i
		}
	}
	return len(engine.DebugLevels)
}

// DNS sends one seafield.dns event for container ref, as the embedded DNS
// does after folding answers (the test chooses Count and the fold).
func (e *Engine) DNS(ref string, r engine.DNSResult) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.lookupContainer(ref)
	if c == nil {
		return false
	}
	attrs := c.attributes()
	for k, v := range r.Attributes() {
		attrs[k] = v
	}
	e.emit("container", engine.DNSAction, c.ID, attrs)
	return true
}

// Upstreams is the embedded DNS mode and upstream list container ref uses
// (mode "default" until set), and false when there is no such container.
func (e *Engine) Upstreams(ref string) (mode string, servers []string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.lookupContainer(ref)
	if c == nil {
		return "", nil, false
	}
	if c.dnsMode == "" {
		return engine.DNSDefault, []string{}, true
	}
	return c.dnsMode, append([]string{}, c.dnsServers...), true
}

func strictDecode(body []byte, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil
}

// dnsOp answers purpose 39.
func (e *Engine) dnsOp(body []byte) any {
	var q engine.DNSSetUpstreams
	if !strictDecode(body, &q) {
		return nil
	}
	servers, err := q.Validate()
	if err != nil {
		return nil
	}
	reply := engine.DNSUpstreamsSet{Reply: engine.Reply{Schema: 1, OpID: q.OpID, Result: engine.OpsApplied}, Mode: q.Mode, Servers: servers}
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.lookupContainer(q.Container)
	if c == nil {
		reply.Result, reply.Reason, reply.Mode, reply.Servers = engine.OpsNotApplied, engine.OpsNotFound, "", []string{}
		return reply
	}
	c.dnsMode, c.dnsServers = q.Mode, servers
	return reply
}

// debugOp answers purpose 40.
func (e *Engine) debugOp(op string, body []byte) any {
	now := time.Now()
	switch op {
	case "log-level":
		var q engine.DebugSetLogLevel
		if !strictDecode(body, &q) {
			return nil
		}
		until, err := q.Validate(now)
		if err != nil {
			return nil
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.level(now)
		d := &e.debug
		if q.Level == "" {
			d.level, d.until = d.configured, time.Time{}
		} else {
			d.level, d.until = q.Level, until
		}
		e.engineLog(now, "info", "log level set to "+d.level)
		r := engine.DebugLogLevelSet{Reply: engine.Reply{Schema: 1, OpID: q.OpID, Result: engine.OpsApplied}, Level: d.level, Configured: d.configured}
		if !d.until.IsZero() {
			r.Until = d.until.Format(time.RFC3339)
		}
		return r
	case "logs":
		var q engine.DebugReadLogs
		if !strictDecode(body, &q) || q.MaxBytes < 0 || q.MaxBytes > engine.DebugMaxBytes {
			return nil
		}
		limit := q.MaxBytes
		if limit == 0 {
			limit = engine.DebugMaxBytes
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.level(now)
		d := &e.debug
		r := engine.DebugLogs{Reply: engine.Reply{Schema: 1, OpID: q.OpID, Result: engine.OpsApplied}, Boot: e.boot, Lines: []engine.DebugLine{}}
		if len(d.lines) > 0 && q.After+1 < d.lines[0].Seq {
			r.Gap = &engine.EventsRange{From: q.After + 1, To: d.lines[0].Seq - 1}
		}
		size := 0
		for _, l := range d.lines {
			if l.Seq <= q.After {
				continue
			}
			raw, _ := json.Marshal(l)
			if len(r.Lines) > 0 && size+len(raw) > limit {
				break
			}
			if len(r.Lines) == 0 {
				r.First = l.Seq
			}
			r.Lines, r.Last, size = append(r.Lines, l), l.Seq, size+len(raw)
		}
		return r
	}
	return nil
}

// updateOp answers purpose 41 as sfed does: the new healthcheck and/or
// max-size and max-file of a local or json-file log are kept in the
// container's config; a running container's health starts over.
func (e *Engine) updateOp(body []byte) any {
	var q engine.UpdateRunningQ
	if !strictDecode(body, &q) || q.Op != "update" || q.Container == "" {
		return nil
	}
	refuse := func(reason string) any {
		return engine.UpdateRunningA{Reply: engine.Reply{Schema: 1, OpID: q.OpID, Result: engine.OpsNotApplied, Reason: reason}}
	}
	if (engine.RunningUpdate{Healthcheck: q.Healthcheck, LogOpts: q.LogOpts}).Validate() != nil {
		return refuse(engine.OpsInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.lookupContainer(q.Container)
	if c == nil {
		return refuse(engine.OpsNotFound)
	}
	if q.LogOpts != nil {
		lc := &c.HostConfig.LogConfig
		if lc.Type != "local" && lc.Type != "json-file" {
			return refuse(engine.OpsInvalid)
		}
		if lc.Config == nil {
			lc.Config = map[string]string{}
		}
		maps.Copy(lc.Config, q.LogOpts)
	}
	if q.Healthcheck != nil {
		h := *q.Healthcheck
		h.Test = slices.Clone(h.Test)
		c.Config.Healthcheck = &h
		if c.State.Running {
			c.State.Health = nil
			if h.Test[0] != "NONE" {
				c.State.Health = &container.Health{Status: container.Starting}
			}
		}
	}
	e.emit("container", "update", c.ID, c.attributes())
	return engine.UpdateRunningA{Reply: engine.Reply{Schema: 1, OpID: q.OpID, Result: engine.OpsApplied}, Healthcheck: c.Config.Healthcheck, LogConfig: c.HostConfig.LogConfig}
}
