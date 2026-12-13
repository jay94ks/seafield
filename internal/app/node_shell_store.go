// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/nodeshell"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The owner node's own node shell session records (feature node-shell-live).
// Non-real-time live data: a node-local bbolt file with fixed retention
// (nodeshell.MaxRecords / MaxBytes), read one record or one page at a time.

type nodeShellStoreState struct {
	mu     sync.Mutex
	store  *nodeshell.Store
	err    error
	closed bool
}

func (r *Runtime) nodeShellLiveActive() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeShellLiveV1)
}

// nodeShellSessions opens the store on first use.
func (r *Runtime) nodeShellSessions() (*nodeshell.Store, error) {
	st := &r.nodeShellStore
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return nil, errors.New("node shell store is closed")
	}
	if st.store == nil && st.err == nil {
		st.store, st.err = nodeshell.OpenStore(filepath.Join(r.nativeRoot, "nodeshell", "sessions.db"))
	}
	return st.store, st.err
}

// closeNodeShellStore closes the file and keeps it closed: a read that races
// shutdown cannot reopen it.
func (r *Runtime) closeNodeShellStore() error {
	st := &r.nodeShellStore
	st.mu.Lock()
	defer st.mu.Unlock()
	st.closed = true
	if st.store == nil {
		return nil
	}
	err := st.store.Close()
	st.store = nil
	return err
}

type nodeShellSessionsRequest struct {
	// Session reads one record; otherwise After/Limit page through them.
	Session string `json:",omitempty"`
	After   string `json:",omitempty"`
	Limit   int    `json:",omitempty"`
}

type nodeShellSessionsReply struct {
	Records []nodeshell.Record
	Next    string `json:",omitempty"`
}

// nodeReadNodeShellSessions serves this node's session records to a cluster
// member (the asking node already checked its user's rights). The reply is
// authenticated by the session's peer key, which is the owner's current key
// in the Raft member directory.
func (r *Runtime) nodeReadNodeShellSessions(_ context.Context, _, _ string, input []byte, v cluster.View) (json.RawMessage, error) {
	var q nodeShellSessionsRequest
	if v.Local || !r.nodeShellLiveActive() || json.Unmarshal(input, &q) != nil {
		return nil, sfcp.ErrAdmission
	}
	store, err := r.nodeShellSessions()
	if err != nil {
		return nil, err
	}
	if q.Session != "" {
		rec, ok := store.Get(q.Session)
		out := nodeShellSessionsReply{}
		if ok {
			out.Records = []nodeshell.Record{rec}
		}
		return json.Marshal(out)
	}
	records, next, err := store.Page(q.After, q.Limit)
	if err != nil {
		return nil, err
	}
	return json.Marshal(nodeShellSessionsReply{Records: records, Next: next})
}

func init() {
	defineNodeRead((*Runtime).nodeReadNodeShellSessions, false, "node-shell-sessions")
}
