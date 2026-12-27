// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeengine"
	"github.com/moby/moby/client"
)

const (
	engineUnit = "sfed.service"
	// engineRestartWait bounds one restart of the engine.
	engineRestartWait = 3 * time.Minute
	// maxNodeFile bounds the node.yaml read for an edit.
	maxNodeFile = 1 << 20
	// restartAge is how far a restart request's time may be from this
	// node's clock.
	restartAge = time.Minute
)

// engineRestart is the one restart of this node's engine at a time, and how
// the last one ended.
type engineRestart struct {
	mu      sync.Mutex
	running bool
	failed  string
	// taken is the time of the newest restart request accepted.
	taken int64
	// run restarts the engine and returns once it serves again; nil runs
	// systemctl.
	run func(context.Context) error
}

// changeNodeEngine applies a change the caller was already authorized for.
func (r *Runtime) changeNodeEngine(ctx context.Context, session access.Session, c nodeengine.Change) nodeengine.ChangeResult {
	out := nodeengine.ChangeResult{Node: c.Node, Action: c.Action}
	switch c.Action {
	case nodeengine.ActionSave:
		out.Code, out.Reason = r.saveEngineSettings(session.User, c)
	case nodeengine.ActionPlan:
		var err error
		if out.Builds, out.Sessions, err = r.engineWork(ctx); err != nil {
			logsub.Warnf(logsub.Engine, "engine restart plan: the engine did not say what runs: %v", err)
			out.Code, out.Reason = nodeengine.CodeFailed, short(err.Error())
		}
	case nodeengine.ActionRestart:
		if out.Code, out.Reason = r.engineRestarts.take(session.User, c.Time, time.Now()); out.Code == "" {
			out.Code, out.Reason = r.restartEngine(session.User)
		}
	}
	s := &r.engineRestarts
	s.mu.Lock()
	out.Restarting = s.running
	if c.Action == nodeengine.ActionStatus && !s.running && s.failed != "" {
		out.Code, out.Reason = nodeengine.CodeRestartFailed, s.failed
	}
	s.mu.Unlock()
	return out
}

// take accepts a restart request's time once: within restartAge of now and
// newer than the last one accepted.
func (s *engineRestart) take(user string, asked int64, now time.Time) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if off := now.Sub(time.UnixMilli(asked)).Abs(); off > restartAge {
		logsub.Warnf(logsub.Engine, "engine restart by %s refused: its time is %s from this node's clock", user, off)
		return nodeengine.CodeClock, off.Round(time.Second).String()
	}
	if asked <= s.taken {
		logsub.Warnf(logsub.Engine, "engine restart by %s refused: the request is not newer than the last one taken", user)
		return nodeengine.CodeUsed, ""
	}
	s.taken = asked
	return "", ""
}

// saveEngineSettings writes the named engine values into node.yaml. It does
// not write daemon.json: sfed.service writes that from node.yaml at every
// start, so the difference says a restart is needed.
func (r *Runtime) saveEngineSettings(user string, c nodeengine.Change) (string, string) {
	path := r.nodeFilePath()
	before, code, err := writeEngineSettings(path, c.Digest, config.EngineChange{Build: c.Build, Quiet: c.Quiet, Wait: c.Wait, Size: c.Size})
	if code != "" {
		logsub.Warnf(logsub.Engine, "engine settings change by %s refused (%s): %v", user, code, err)
		reason := ""
		if err != nil {
			reason = short(err.Error())
		}
		return code, reason
	}
	after, _ := wantedNode(path, r.installation.config)
	logsub.Infof(logsub.Engine, "engine settings changed by %s in %s: %+v -> %+v", user, path, engineSettings(before.Engine), engineSettings(after.Engine))
	return "", ""
}

// writeEngineSettings edits node.yaml at path if its SHA-256 is digest. The
// new text passes the check sfcd reads the file with before it replaces the
// old one, atomically, keeping owner and mode. before is the old file.
func writeEngineSettings(path, digest string, c config.EngineChange) (before config.Node, code string, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return before, nodeengine.CodeFileUnwritable, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return before, nodeengine.CodeFileLink, nil
	}
	if !info.Mode().IsRegular() {
		return before, nodeengine.CodeFileUnwritable, errors.New("node.yaml is not a regular file")
	}
	raw, err := readNodeFile(path)
	if err != nil {
		return before, nodeengine.CodeFileUnwritable, err
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != digest {
		return before, nodeengine.CodeFileChanged, nil
	}
	if before, err = config.LoadNode(path); err != nil {
		return before, nodeengine.CodeFileInvalid, err
	}
	edited, err := config.SetEngine(raw, c)
	switch {
	case errors.Is(err, config.ErrEngineValue):
		return before, nodeengine.CodeValue, err
	case err != nil:
		return before, nodeengine.CodeFileLayout, err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".node-*.yaml")
	if err != nil {
		return before, nodeengine.CodeFileUnwritable, err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	_, err = temp.Write(edited)
	if err == nil {
		err = temp.Chmod(info.Mode().Perm())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && err == nil {
		err = temp.Chown(int(st.Uid), int(st.Gid))
	}
	if err == nil {
		err = temp.Sync()
	}
	if err != nil {
		return before, nodeengine.CodeFileUnwritable, err
	}
	if _, err = config.LoadNode(temp.Name()); err != nil {
		return before, nodeengine.CodeFileInvalid, err
	}
	// The file may have been changed while the new text was made.
	if now, err := readNodeFile(path); err != nil || string(now) != string(raw) {
		return before, nodeengine.CodeFileChanged, err
	}
	if err = os.Rename(temp.Name(), path); err != nil {
		return before, nodeengine.CodeFileUnwritable, err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return before, "", nil
}

func readNodeFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxNodeFile+1))
	if err == nil && len(raw) > maxNodeFile {
		err = errors.New("node.yaml is too large to edit")
	}
	return raw, err
}

// fileDigest is the SHA-256 of node.yaml at path, empty when it is unread.
func fileDigest(path string) string {
	raw, err := readNodeFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// engineWork counts what a restart of the engine ends: image builds being
// solved and exec sessions that run.
func (r *Runtime) engineWork(ctx context.Context) (builds, sessions int, err error) {
	if native := r.imageBuild.native; native != nil {
		builds = native.Solving()
	}
	if r.docker == nil {
		return builds, 0, errors.New("this server has no engine")
	}
	ctx, cancel := context.WithTimeout(ctx, nodeEngineWait)
	defer cancel()
	list, err := r.docker.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return builds, 0, err
	}
	for _, item := range list.Items {
		inspected, err := r.docker.API.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})
		if err != nil {
			return builds, sessions, err
		}
		for _, id := range inspected.Container.ExecIDs {
			if e, err := r.docker.API.ExecInspect(ctx, id, client.ExecInspectOptions{}); err == nil && e.Running {
				sessions++
			}
		}
	}
	return builds, sessions, nil
}

// restartEngine starts a restart of this node's engine and returns at once.
// Containers keep running: the engine has live-restore.
func (r *Runtime) restartEngine(user string) (string, string) {
	s := &r.engineRestarts
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		logsub.Warnf(logsub.Engine, "engine restart by %s refused: one is under way", user)
		return nodeengine.CodeBusy, ""
	}
	run := s.run
	if run == nil {
		run = r.systemctlRestartEngine
	}
	s.running, s.failed = true, ""
	logsub.Infof(logsub.Engine, "engine restart asked by %s", user)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ctx, cancel := context.WithTimeout(r.ctx, engineRestartWait)
		defer cancel()
		err := run(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.running = false
		if err != nil {
			s.failed = short(err.Error())
			logsub.Warnf(logsub.Engine, "engine restart failed: %v", err)
			return
		}
		logsub.Infof(logsub.Engine, "engine restarted")
	}()
	return "", ""
}

// systemctlRestartEngine restarts sfed and waits until it answers. An error
// carries the unit's state.
func (r *Runtime) systemctlRestartEngine(ctx context.Context) error {
	if out, err := exec.CommandContext(ctx, "systemctl", "restart", engineUnit).CombinedOutput(); err != nil {
		show, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		state, _ := exec.CommandContext(show, "systemctl", "show", engineUnit, "-p", "Result,ExecMainStatus,ActiveState").Output()
		return errors.New(strings.Join(strings.Fields(string(state)), " ") + " (" + strings.TrimSpace(string(out)) + ")")
	}
	for r.docker != nil {
		if _, err := r.docker.Ping(ctx); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return errors.New("the engine was restarted but does not answer")
		case <-time.After(time.Second):
		}
	}
	return nil
}
