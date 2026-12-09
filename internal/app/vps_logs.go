// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"net"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vps"
)

// sfcli vps logs (Jay 2026-12-05 20:16 KST): the leader reads a VPS
// server's sfcd journal over SSH with the login it sets the server up with,
// so a server that is still installing or did not join can be looked at
// without the provider's console. The login (a vendor password, the setup
// key, the account key) never leaves the leader; only the log does.

// vpsLogsTimeout bounds one read: the SSH dial and two short commands.
const vpsLogsTimeout = 45 * time.Second

// vpsLogsInput is the "vps-logs" leader read's input: the query and the
// user the asking node checked (for the leader's log line).
type vpsLogsInput struct {
	User  string
	Query control.VPSLogsQuery
}

// readVPSLogs asks the leader to read a server's sfcd log (directly when
// this is it).
func (r *Runtime) readVPSLogs(ctx context.Context, user string, q control.VPSLogsQuery) (control.VPSLogs, error) {
	raw, err := json.Marshal(vpsLogsInput{User: user, Query: q})
	if err != nil {
		return control.VPSLogs{}, err
	}
	reply, err := r.appCall(ctx, "vps-logs", raw)
	if err != nil {
		return control.VPSLogs{}, err
	}
	var out control.VPSLogs
	if reply.Code != "ok" || json.Unmarshal(reply.Data, &out) != nil || out.Name != q.Name {
		return control.VPSLogs{}, errNoAppLeader
	}
	return out, nil
}

func (r *Runtime) nodeReadVPSLogs(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	// Leader memory only (host keys, setup keys); the asking node checked
	// the user session.
	if !r.Engine().IsLeader() {
		return nil, sfcp.ErrAdmission
	}
	in, err := schema.Decode[vpsLogsInput](input)
	if err != nil || !in.Query.Valid() {
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(r.vpsServerLogs(ctx, v, in.User, in.Query))
}

// vpsServerLogs reads q's server log over SSH. Why it could not is in
// Error, for the user.
func (r *Runtime) vpsServerLogs(ctx context.Context, v cluster.View, user string, q control.VPSLogsQuery) control.VPSLogs {
	out := control.VPSLogs{Name: q.Name, ReadAt: time.Now().Unix()}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		out.Error = "read the members"
		return out
	}
	if e, ok := members.Entry(r.installation.record.Root.Self.ID); ok {
		out.Leader = string(e.Peer.Name)
	}
	target, ok := r.vpsLogTarget(v, string(q.Name))
	if !ok {
		out.Error = fmt.Sprintf("no VPS server %q", q.Name)
		return out
	}
	if target.PublicIP == "" {
		out.Error = fmt.Sprintf("VPS server %s has no public address yet", q.Name)
		return out
	}
	out.Address = target.PublicIP
	accounts, err := r.controlPolicy.VPSAccounts(v.State)
	if err != nil {
		out.Error = "read the provider accounts"
		return out
	}
	account, ok := accounts.Account(target.Account)
	if !ok {
		out.Error = fmt.Sprintf("no provider account %q", target.Account)
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, vpsLogsTimeout)
	defer cancel()
	mem := r.vps.sshMemory()
	pin := target.Name + "/" + target.PublicIP
	login, err := r.vpsLogLogin(ctx, account, target, mem, pin)
	if err != nil {
		out.Error = "no SSH login: " + vpsLogCause(err)
		return out
	}
	sh, seen, err := dialVPSShell(ctx, net.JoinHostPort(target.PublicIP, "22"), login, mem.hostKey(pin))
	if err != nil {
		out.Error = "ssh: " + vpsLogCause(err)
		return out
	}
	defer sh.Close()
	mem.pinHostKey(pin, seen)
	out = readVPSJournal(ctx, withOutputLimit(sh, control.VPSLogsMaxBytes+1), q, out)
	if out.Error == "" {
		logsub.Infof(logsub.Members, "vps: %s: sfcd log (%d lines) read over SSH for %s", q.Name, q.Lines, user)
	}
	return out
}

// readVPSJournal runs the read-only commands on sh and fills out.
func readVPSJournal(ctx context.Context, sh vpsShell, q control.VPSLogsQuery, out control.VPSLogs) control.VPSLogs {
	active, err := sh.Run(ctx, "systemctl is-active sfcd 2>&1 || true", nil)
	if err != nil {
		out.Error = "systemctl: " + vpsLogCause(err)
		return out
	}
	out.Active = strings.TrimSpace(string(active))
	journal, err := sh.Run(ctx, fmt.Sprintf("journalctl -u sfcd --no-pager -o short-iso -n %d 2>&1 | tail -c %d", q.Lines, control.VPSLogsMaxBytes+1), nil)
	if err != nil {
		out.Error = "journalctl: " + vpsLogCause(err)
		return out
	}
	if len(journal) > control.VPSLogsMaxBytes {
		// Keep the end, from the first whole line.
		journal = journal[len(journal)-control.VPSLogsMaxBytes:]
		if i := bytes.IndexByte(journal, '\n'); i >= 0 {
			journal = journal[i+1:]
		}
		out.Truncated = true
	}
	out.Journal = strings.ToValidUTF8(string(journal), "�")
	// A join runs over SSH, not as the unit: its process and output file.
	procs, err := sh.Run(ctx, "pgrep -a sfcd 2>&1 | head -c 2048 || true", nil)
	if err == nil {
		out.Processes = strings.ToValidUTF8(strings.TrimSpace(string(procs)), "�")
	}
	joins, err := sh.Run(ctx, fmt.Sprintf("tail -c %d %s 2>/dev/null || true", control.VPSJoinLogMaxBytes, vpsJoinLog), nil)
	if err == nil {
		out.JoinLog = strings.ToValidUTF8(string(joins), "�")
	}
	return out
}

// vpsLogTarget is the managed or owned VPS server called name.
func (r *Runtime) vpsLogTarget(v cluster.View, name string) (vpsTarget, bool) {
	if catalog, err := r.controlPolicy.VPS(v.State); err == nil {
		if s, ok := catalog.Server(nodeid.Name(name)); ok {
			return managedTarget(r.controlPolicy.Cluster, s), true
		}
	}
	if owned, err := r.controlPolicy.OwnedVPS(v.State); err == nil {
		if s, ok := owned.Server(nodeid.Name(name)); ok {
			return ownedTarget(r.controlPolicy.Cluster, s), true
		}
	}
	return vpsTarget{}, false
}

// vpsLogLogin is the login a log read uses: the account key for an owned
// server; for a managed one the setup key this leader put there while it
// lasts, otherwise the vendor's login. Unlike vpsLoginFor it never makes or
// places a setup key: a log read changes nothing on the server.
func (r *Runtime) vpsLogLogin(ctx context.Context, account control.VPSAccount, server vpsTarget, mem *vpsSSHMemory, pin string) (vpsLogin, error) {
	if !server.Managed {
		return r.vpsLoginFor(ctx, account, server, mem, pin)
	}
	if key, ok := mem.placedSetupKey(pin, time.Now()); ok {
		return vpsLogin{Key: key}, nil
	}
	cred, err := r.vpsCredential(account)
	if err != nil {
		return vpsLogin{}, fmt.Errorf("open account key")
	}
	vendor, ok := vps.LookupManaged(account.Vendor)
	if !ok || server.InstanceID == "" {
		return vpsLogin{}, fmt.Errorf("no managed vendor or instance ID")
	}
	in, err := vendor.New(cred, r.vps.env).Instance(ctx, server.InstanceID)
	if err != nil {
		return vpsLogin{}, fmt.Errorf("read instance %s for its login: %s", server.InstanceID, vpsReadCause(err))
	}
	return vpsLoginFromInstance(in)
}
