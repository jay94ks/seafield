// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcp"
)

const methodPauseObserve = "node-pause-observe"

func init() {
	defineNodeRead((*Runtime).nodeReadPauseStatus, false, methodPauseObserve)
}

func (r *Runtime) pauseStatus() (control.PauseStatus, error) {
	out := control.PauseStatus{Schema: 1, Node: r.installation.record.Root.Self.ID}
	if r.reports == nil {
		return out, nil
	}
	rec, err := r.loadPause()
	if err != nil || rec == nil || rec.Lifted {
		return out, err
	}
	out.Revision, out.Done, out.Total = rec.Revision, rec.Done != 0, len(rec.Rows)
	for _, row := range rec.Rows {
		if row.State == pauseStopped {
			out.Stopped++
		} else if len(out.Left) < control.MaxPauseLeft {
			out.Left = append(out.Left, control.PauseLeft{Name: cmp.Or(row.Task, row.Native), Why: row.Why})
		}
	}
	return out, nil
}

// pauseProgress is what the host report says about the server's pause. A
// build that knows the field has app-pause-wait, so a cluster with it can
// read the report.
func pauseProgress(readable bool, status control.PauseStatus) *observability.PauseProgress {
	if !readable || status.Revision == 0 {
		return nil
	}
	return &observability.PauseProgress{Revision: status.Revision, Done: status.Done, Stopped: status.Stopped, Total: status.Total}
}

// readPauseStatus asks node about its own pause.
func (r *Runtime) readPauseStatus(ctx context.Context, v cluster.View, node string) (control.PauseStatus, error) {
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return control.PauseStatus{}, err
	}
	entry, ok := d.Entry(node)
	if !ok {
		return control.PauseStatus{}, fmt.Errorf("no node %s", node)
	}
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if err != nil {
		return control.PauseStatus{}, err
	}
	if key == r.commandIdentity().Public {
		return r.pauseStatus()
	}
	return askOwner[control.PauseStatus](ctx, r, key, methodPauseObserve, struct{}{})
}

// nodeReadPauseStatus answers a member.
func (r *Runtime) nodeReadPauseStatus(_ context.Context, _, key string, _ []byte, _ cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: unreadable caller key", sfcp.ErrAdmission)
	}
	if peer, known := r.Mesh.Peer(sfcp.Identity(caller)); !known || !peer.Member {
		return nil, fmt.Errorf("%w: the caller is not a member", sfcp.ErrAdmission)
	}
	out, err := r.pauseStatus()
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
