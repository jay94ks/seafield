// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Node key (devel/design/node-key.md): this node's sfcd keeps root's
// authorized_keys in line with its own request in the committed local view.
// It puts the one line named control.NodeKeyName while the request is
// approved, unexpired and the node shell toggle is on for this node, and
// removes that line as soon as any of those stops holding (expiry, revoke,
// denial, the toggle going off, the view being unreadable). No approval is
// needed to remove. Every other line of the file stays exactly as it is.
// Nothing about putting or removing is written to Raft.

const nodeKeyAuthorizedKeys = "/root/.ssh/authorized_keys"

// nodeKeyRecheck bounds how long the node goes without looking again when
// no change wakes it: the next expiry comes sooner when one is pending.
const nodeKeyRecheck = time.Minute

type nodeKeyRuntime struct {
	mu     sync.Mutex
	node   string
	file   string
	status control.NodeKeyStatus
}

func (r *Runtime) startNodeKey(node string) {
	if r.historicalOwner || r.holdsOff("worker:node-key") {
		return
	}
	r.nodeKey = &nodeKeyRuntime{node: node, file: nodeKeyAuthorizedKeys}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.nodeKeyLoop()
	}()
}

func (r *Runtime) nodeKeyLoop() {
	for {
		changed := r.Engine().Changes()
		wait := r.reconcileNodeKey(time.Now())
		if !waitModulePass(r.ctx, changed, false, wait) {
			return
		}
	}
}

// NodeKeyStatus reports what this node holds.
func (r *Runtime) NodeKeyStatus() control.NodeKeyStatus {
	if r.nodeKey == nil {
		return control.NodeKeyStatus{}
	}
	r.nodeKey.mu.Lock()
	defer r.nodeKey.mu.Unlock()
	return r.nodeKey.status
}

type nodeKeyStatusRequest struct {
	Schema uint8
	Node   string
}

// serveNodeKey answers SFCP purpose 27 for members: what this node holds.
func (r *Runtime) serveNodeKey() error {
	return r.Mesh.OnNodeKey(func(_ context.Context, _ *sfcp.Session, body []byte) ([]byte, error) {
		q, err := schema.Decode[nodeKeyStatusRequest](body)
		if err != nil || q.Schema != 1 || r.nodeKey == nil || q.Node != r.nodeKey.node {
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(r.NodeKeyStatus())
	})
}

// nodeKeyStatus asks node (owner is its current key) over purpose 27, or
// answers itself.
func (r *Runtime) nodeKeyStatus(ctx context.Context, node string, owner [32]byte) (control.NodeKeyStatus, error) {
	if owner == r.commandIdentity().Public || owner == r.Identity.Public {
		return r.NodeKeyStatus(), nil
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member || peer.ID != node {
		return control.NodeKeyStatus{}, sfcp.ErrAdmission
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return control.NodeKeyStatus{}, err
	}
	raw, _ := json.Marshal(nodeKeyStatusRequest{Schema: 1, Node: node})
	reply, err := session.CallNodeKey(ctx, raw)
	if err != nil {
		return control.NodeKeyStatus{}, err
	}
	out, err := schema.DecodeLenient[control.NodeKeyStatus](reply)
	if err != nil || out.Node != node {
		return control.NodeKeyStatus{}, sfcp.ErrAdmission
	}
	return out, nil
}

// reconcileNodeKey makes the file match the committed local view at now and
// returns how long to wait before looking again.
func (r *Runtime) reconcileNodeKey(now time.Time) time.Duration {
	k := r.nodeKey
	want, status := "", control.NodeKeyStatus{Node: k.node}
	wait := nodeKeyRecheck
	if view, err := r.Engine().Read(r.ctx, false); err == nil {
		rec, policy, ok, err := r.controlPolicy.NodeKeyOwner(view.State, r.commandIdentity().Public, k.node)
		_, print, valid := control.NormalizeNodeKey(rec.PublicKey)
		// The node checks the key it writes against the approved fingerprint.
		if err == nil && ok && valid && print == rec.Fingerprint && rec.Active(policy, now.Unix()) {
			want = rec.Line()
			status = control.NodeKeyStatus{Node: k.node, Placed: true, ID: rec.ID, Fingerprint: rec.Fingerprint, Until: rec.Until}
			if left := time.Unix(rec.Until, 0).Sub(now); left < wait {
				wait = max(left, time.Second)
			}
		}
	}
	if err := writeNodeKeyLine(k.file, want); err != nil {
		status = control.NodeKeyStatus{Node: k.node, Error: "authorized_keys: " + errors.Unwrap(err).Error()}
		if want == "" {
			status.Error = "remove: " + status.Error
		}
		logsub.Warnf(logsub.Members, "node key: %s", status.Error)
		wait = min(wait, 10*time.Second)
	}
	k.mu.Lock()
	k.status = status
	k.mu.Unlock()
	return wait
}

// writeNodeKeyLine makes line the one line of file named
// control.NodeKeyName ("" removes it), leaving every other line as it is.
// It writes only when something changes.
func writeNodeKeyLine(file, line string) error {
	old, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		if line == "" {
			return nil
		}
		old, err = nil, os.MkdirAll(filepath.Dir(file), 0o700)
	}
	if err != nil {
		return &fs.PathError{Op: "read", Path: file, Err: err}
	}
	var out bytes.Buffer
	for _, l := range strings.SplitAfter(string(old), "\n") {
		if l == "" || strings.HasSuffix(strings.TrimRight(l, "\r\n"), " "+control.NodeKeyName) {
			continue
		}
		out.WriteString(l)
		if !strings.HasSuffix(l, "\n") {
			out.WriteByte('\n')
		}
	}
	if line != "" {
		out.WriteString(line + "\n")
	}
	if bytes.Equal(out.Bytes(), old) {
		return nil
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(file); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := file + ".sfc"
	if err := os.WriteFile(tmp, out.Bytes(), mode); err != nil {
		return &fs.PathError{Op: "write", Path: file, Err: err}
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return &fs.PathError{Op: "write", Path: file, Err: err}
	}
	return nil
}
