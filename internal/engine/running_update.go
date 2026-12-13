// SPDX-License-Identifier: Apache-2.0

package engine

// Purpose 41 EngineUpdate (sfed serves, seafield/docs/sfcd-socket.md):
// change a container's healthcheck, or the rotation limits of its local or
// json-file log, without replacing it. The engine keeps the new values in
// the container's config, so inspect shows them, and applies them to a
// running container at once: its health checks restart with the new
// settings, and its log rotates by the new limits from the next write.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/docker/go-units"
	"github.com/moby/moby/api/types/container"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// RunningUpdate is what UpdateRunning changes. A nil field stays as it is.
// Healthcheck {Test: ["NONE"]} turns checks off. LogOpts takes only
// max-size and max-file, for a container whose log driver is local or
// json-file; any other logging change needs a new container.
type RunningUpdate struct {
	Healthcheck *container.HealthConfig
	LogOpts     map[string]string
	// MemoryHigh and MemorySwapHigh are cgroup v2 memory.high and
	// memory.swap.high in bytes (sfed patch 0042). A kernel without
	// memory.swap.high ignores the swap one.
	MemoryHigh, MemorySwapHigh *int64
}

// RunningUpdateResult is the container's values after the update.
type RunningUpdateResult struct {
	Healthcheck *container.HealthConfig
	LogConfig   container.LogConfig
}

// UpdateRunningQ is op "update"; its field order is the engine's.
type UpdateRunningQ struct {
	Request
	Container   string
	Healthcheck *container.HealthConfig
	LogOpts     map[string]string
	// Sent only when set, so a request without them is the one older
	// engines read.
	MemoryHigh     *int64 `json:",omitempty"`
	MemorySwapHigh *int64 `json:",omitempty"`
}

// UpdateRunningA is its answer.
type UpdateRunningA struct {
	Reply
	Healthcheck *container.HealthConfig
	LogConfig   container.LogConfig
}

// RunningLogKeys are the log options UpdateRunning changes.
var RunningLogKeys = []string{"max-size", "max-file"}

var (
	// ErrRunningUpdateUnsupported: the engine did not answer purpose 41 (an
	// sfed without it closes the stream), or there is no engine session.
	ErrRunningUpdateUnsupported = errors.New("the engine does not change containers in place (purpose 41)")
	// ErrRunningUpdateRefused: the engine answered not-applied; nothing
	// changed. Its Reason follows in the message.
	ErrRunningUpdateRefused = errors.New("the engine refused the in-place update")
)

// Validate checks u before it is sent, with the engine's rules.
func (u RunningUpdate) Validate() error {
	if u.Healthcheck == nil && u.LogOpts == nil && u.MemoryHigh == nil && u.MemorySwapHigh == nil {
		return errors.New("running update changes nothing")
	}
	for _, m := range []*int64{u.MemoryHigh, u.MemorySwapHigh} {
		if m != nil && *m <= 0 {
			return errors.New("memory high must be a positive count of bytes")
		}
	}
	if h := u.Healthcheck; h != nil {
		if len(h.Test) == 0 {
			return errors.New("healthcheck test is empty; use [\"NONE\"] to turn checks off")
		}
		switch h.Test[0] {
		case "NONE":
			if len(h.Test) != 1 {
				return errors.New("healthcheck NONE takes no command")
			}
		case "CMD", "CMD-SHELL":
			if len(h.Test) < 2 {
				return fmt.Errorf("healthcheck %s needs a command", h.Test[0])
			}
		default:
			return fmt.Errorf("healthcheck test %q is not NONE, CMD or CMD-SHELL", h.Test[0])
		}
		for _, d := range []int64{int64(h.Interval), int64(h.Timeout), int64(h.StartPeriod), int64(h.StartInterval)} {
			if d != 0 && d < int64(container.MinimumDuration) {
				return fmt.Errorf("healthcheck durations must be at least %v", container.MinimumDuration)
			}
		}
		if h.Retries < 0 {
			return errors.New("healthcheck retries must not be negative")
		}
	}
	for k, v := range u.LogOpts {
		switch k {
		case "max-size":
			if n, err := units.FromHumanSize(v); err != nil || n <= 0 {
				return fmt.Errorf("max-size %q is not a positive size", v)
			}
		case "max-file":
			if n, err := strconv.Atoi(v); err != nil || n < 1 {
				return fmt.Errorf("max-file %q is not a count of 1 or more", v)
			}
		default:
			return fmt.Errorf("log option %q cannot change in place", k)
		}
	}
	return nil
}

// UpdateRunning changes native's healthcheck and/or log rotation limits in
// place and returns its values after. A refusal (ErrRunningUpdateRefused)
// changed nothing.
func (c *Client) UpdateRunning(ctx context.Context, native string, u RunningUpdate) (RunningUpdateResult, error) {
	if native == "" {
		return RunningUpdateResult{}, errors.New("running update needs a container")
	}
	if err := u.Validate(); err != nil {
		return RunningUpdateResult{}, err
	}
	if c.Session == nil {
		return RunningUpdateResult{}, ErrRunningUpdateUnsupported
	}
	s, ok := c.Session()
	if !ok {
		return RunningUpdateResult{}, errors.New("engine is not connected")
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	q := UpdateRunningQ{Request: Request{Schema: 1, Op: "update", OpID: "update:" + hex.EncodeToString(id[:]), BootID: c.BootID}, Container: native, Healthcheck: u.Healthcheck, LogOpts: u.LogOpts, MemoryHigh: u.MemoryHigh, MemorySwapHigh: u.MemorySwapHigh}
	body, err := json.Marshal(q)
	if err != nil {
		return RunningUpdateResult{}, err
	}
	reply, err := s.Call(ctx, sfcp.Frame{Purpose: sfcp.EngineUpdate, Kind: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: body}}}, sfcp.CallOptions{CloseWrite: true})
	if err != nil {
		if ctx.Err() != nil {
			return RunningUpdateResult{}, err
		}
		return RunningUpdateResult{}, fmt.Errorf("%w: %v", ErrRunningUpdateUnsupported, err)
	}
	if len(reply.Fields) != 1 {
		return RunningUpdateResult{}, errors.New("engine update: bad answer")
	}
	var a UpdateRunningA
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return RunningUpdateResult{}, err
	}
	switch {
	case a.Schema != 1 || a.OpID != q.OpID:
		return RunningUpdateResult{}, errors.New("engine answer does not match the request")
	case a.Result == OpsNotApplied:
		return RunningUpdateResult{}, fmt.Errorf("%w: %s", ErrRunningUpdateRefused, a.Reason)
	case a.Result != OpsApplied:
		return RunningUpdateResult{}, fmt.Errorf("engine answered %s %s", a.Result, a.Reason)
	}
	return RunningUpdateResult{Healthcheck: a.Healthcheck, LogConfig: a.LogConfig}, nil
}
