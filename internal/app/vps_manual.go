// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A slow or failed VPS join is the admin's to handle (Jay 2026-12-10
// 00:38 KST): the admin can have the leader try the SSH step again now,
// or take the vendor's login and finish by hand over SSH. Either way a
// join that completes goes on the usual way (installed, the learner
// catches up, the lifecycle runs); nothing here changes a record.

// vpsServerInput is the input of the "vps-login" and "vps-retry-join"
// leader reads: the server and the user the asking node checked (for the
// leader's log line).
type vpsServerInput struct {
	User  string
	Query control.VPSServerQuery
}

// vpsRetries holds the servers an admin asked to retry, until the vps
// loop takes them.
type vpsRetries struct {
	mu    sync.Mutex
	names map[string]bool
}

func (q *vpsRetries) add(name string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.names == nil {
		q.names = map[string]bool{}
	}
	q.names[name] = true
}

// take reports whether name was asked for, and forgets it.
func (q *vpsRetries) take(name string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	ok := q.names[name]
	delete(q.names, name)
	return ok
}

func (r *Runtime) readVPSLogin(ctx context.Context, user string, q control.VPSServerQuery) (control.VPSLogin, error) {
	var out control.VPSLogin
	return out, r.vpsLeaderRead(ctx, "vps-login", user, q, &out, func() bool { return out.Name == q.Name })
}

func (r *Runtime) retryVPSJoin(ctx context.Context, user string, q control.VPSServerQuery) (control.VPSRetryJoin, error) {
	var out control.VPSRetryJoin
	return out, r.vpsLeaderRead(ctx, "vps-retry-join", user, q, &out, func() bool { return out.Name == q.Name })
}

// vpsLeaderRead asks the leader (this node when it is) for method about
// one server and decodes its answer into out.
func (r *Runtime) vpsLeaderRead(ctx context.Context, method, user string, q control.VPSServerQuery, out any, ok func() bool) error {
	raw, err := json.Marshal(vpsServerInput{User: user, Query: q})
	if err != nil {
		return err
	}
	reply, err := r.appCall(ctx, method, raw)
	if err != nil {
		return err
	}
	if reply.Code != "ok" || json.Unmarshal(reply.Data, out) != nil || !ok() {
		return errNoAppLeader
	}
	return nil
}

func (r *Runtime) nodeReadVPSLogin(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	in, err := r.vpsServerRead(input)
	if err != nil {
		return nil, err
	}
	return json.Marshal(r.vpsServerLogin(ctx, v, in.User, in.Query.Name))
}

func (r *Runtime) nodeReadVPSRetryJoin(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	in, err := r.vpsServerRead(input)
	if err != nil {
		return nil, err
	}
	out := control.VPSRetryJoin{Name: in.Query.Name, Leader: r.vpsLeaderName(v)}
	if _, err := r.vpsInstalling(v, in.Query.Name); err != "" {
		out.Error = err
		return json.Marshal(out)
	}
	r.vps.retries.add(string(in.Query.Name))
	logsub.Infof(logsub.Members, "vps: %s: SSH install and join step asked again by %s", in.Query.Name, in.User)
	return json.Marshal(out)
}

// vpsServerRead admits a leader read about one server: leader memory only;
// the asking node checked the user session.
func (r *Runtime) vpsServerRead(input []byte) (vpsServerInput, error) {
	if !r.Engine().IsLeader() {
		return vpsServerInput{}, sfcp.ErrAdmission
	}
	in, err := schema.Decode[vpsServerInput](input)
	if err != nil || !in.Query.Valid() {
		return vpsServerInput{}, sfcp.ErrAdmission
	}
	return in, nil
}

func (r *Runtime) vpsLeaderName(v cluster.View) string {
	if members, err := r.controlPolicy.Members(v.State); err == nil {
		if e, ok := members.Entry(r.installation.record.Root.Self.ID); ok {
			return string(e.Peer.Name)
		}
	}
	return ""
}

// vpsInstalling is the managed server name while it installs or joins;
// otherwise why not (for the user).
func (r *Runtime) vpsInstalling(v cluster.View, name nodeid.Name) (control.VPSServer, string) {
	catalog, err := r.controlPolicy.VPS(v.State)
	if err != nil {
		return control.VPSServer{}, "read the VPS servers"
	}
	s, ok := catalog.Server(name)
	if !ok {
		return control.VPSServer{}, fmt.Sprintf("no cluster-created VPS server %q", name)
	}
	if s.Phase != control.VPSInstalling {
		return control.VPSServer{}, fmt.Sprintf("VPS server %s is %s, not installing or joining", name, s.Phase)
	}
	return s, ""
}

// vpsServerLogin reads an installing managed server's vendor login.
func (r *Runtime) vpsServerLogin(ctx context.Context, v cluster.View, user string, name nodeid.Name) control.VPSLogin {
	out := control.VPSLogin{Name: name, Leader: r.vpsLeaderName(v)}
	server, why := r.vpsInstalling(v, name)
	if why != "" {
		out.Error = why
		return out
	}
	accounts, err := r.controlPolicy.VPSAccounts(v.State)
	if err != nil {
		out.Error = "read the provider accounts"
		return out
	}
	account, ok := accounts.Account(server.Account)
	if !ok {
		out.Error = fmt.Sprintf("no provider account %q", server.Account)
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, vpsLogsTimeout)
	defer cancel()
	target := managedTarget(r.controlPolicy.Cluster, server)
	// The vendor's login only: a setup key the leader placed stays with it.
	login, err := r.vpsLogLogin(ctx, account, target, newVPSSSHMemory(), "")
	if err != nil {
		out.Error = "no SSH login: " + vpsLogCause(err)
		return out
	}
	out.Address, out.Port, out.User, out.Password = server.PublicIP, 22, login.User, login.Password
	if raw := r.vps.sshMemory().hostKey(target.Name + "/" + target.PublicIP); raw != nil {
		if key, err := ssh.ParsePublicKey(raw); err == nil {
			out.HostKey = ssh.FingerprintSHA256(key)
		}
	}
	logsub.Infof(logsub.Members, "vps: %s: vendor SSH login shown to %s", name, user)
	return out
}
