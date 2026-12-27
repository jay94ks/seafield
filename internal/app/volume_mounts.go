// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// volumeMountAskTime bounds the question to one server.
const volumeMountAskTime = 2 * time.Second

func init() {
	defineNodeRead((*Runtime).nodeReadVolumeMounts, false, "volume-mounts-observe")
}

// volumeMountState is one server's answer about a Volume generation.
type volumeMountState struct {
	Mounted bool
	Error   string `json:",omitempty"`
}

func (r *Runtime) localVolumeMountState(scope volumes.Scope) (volumeMountState, error) {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.remoteMounts == nil {
		return volumeMountState{}, errors.New("shared volumes are not served here")
	}
	held, mounted, failed := r.remoteMounts.Status(scope)
	return volumeMountState{Mounted: held != 0 && mounted == held, Error: failed}, nil
}

func (r *Runtime) nodeReadVolumeMounts(_ context.Context, _, key string, input []byte, _ cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	if peer, known := r.Mesh.Peer(sfcp.Identity(caller)); !known || !peer.Member {
		return nil, sfcp.ErrAdmission
	}
	scope, err := schema.Decode[volumes.Scope](input)
	if err != nil {
		return nil, err
	}
	value, err := r.localVolumeMountState(scope)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// volumeMounts asks each server of consumers, at once, whether it has scope
// mounted.
func (r *Runtime) volumeMounts(ctx context.Context, scope volumes.Scope, consumers []volumes.Consumer) []api.VolumeMount {
	return askVolumeMounts(ctx, consumers, func(ctx context.Context, c volumes.Consumer) (volumeMountState, string) {
		return r.askVolumeMount(ctx, scope, c)
	})
}

// askVolumeMounts makes one row per server of consumers; ask returns the
// server's answer, or the state that says why there is none.
func askVolumeMounts(ctx context.Context, consumers []volumes.Consumer, ask func(context.Context, volumes.Consumer) (volumeMountState, string)) []api.VolumeMount {
	rows := []api.VolumeMount{}
	first := []volumes.Consumer{}
	at := map[string]int{}
	for _, c := range consumers {
		i, ok := at[c.Runner]
		if !ok {
			i = len(rows)
			at[c.Runner] = i
			rows = append(rows, api.VolumeMount{Node: c.Runner})
			first = append(first, c)
		}
		rows[i].Consumers++
		rows[i].Writable = rows[i].Writable || c.Writable
	}
	var wait sync.WaitGroup
	for i := range rows {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ctx, cancel := context.WithTimeout(ctx, volumeMountAskTime)
			defer cancel()
			value, without := ask(ctx, first[i])
			switch {
			case without != "":
				rows[i].State = without
			case value.Mounted:
				rows[i].State = api.VolumeMounted
			default:
				rows[i].State, rows[i].Error = api.VolumeNotMounted, value.Error
			}
		}()
	}
	wait.Wait()
	slices.SortFunc(rows, func(a, b api.VolumeMount) int { return strings.Compare(a.Node, b.Node) })
	return rows
}

func (r *Runtime) askVolumeMount(ctx context.Context, scope volumes.Scope, c volumes.Consumer) (volumeMountState, string) {
	key, ok := c.GoneKey()
	if !ok {
		return volumeMountState{}, api.VolumeMountUnknown
	}
	if _, local := r.nativeOwner(key); local {
		value, err := r.localVolumeMountState(scope)
		if err != nil {
			return value, api.VolumeMountUnknown
		}
		return value, ""
	}
	peer, ok := r.resourcePeer(ctx, c.Runner, key)
	if !ok || !peer.Member || peer.ID != c.Runner {
		return volumeMountState{}, api.VolumeMountNoAnswer
	}
	body, err := json.Marshal(scope)
	if err != nil {
		return volumeMountState{}, api.VolumeMountUnknown
	}
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.commandIdentity(), scope.Cluster, peer, cluster.ManagementRequest{Method: "volume-mounts-observe", Input: body})
	var refused *cluster.ManagementError
	if errors.As(err, &refused) && refused.Code != "transport" {
		// An sfcd that does not know this question refuses it.
		return volumeMountState{}, api.VolumeMountUnknown
	}
	if err != nil {
		return volumeMountState{}, api.VolumeMountNoAnswer
	}
	value, err := schema.Decode[volumeMountState](reply.Data)
	if err != nil {
		return volumeMountState{}, api.VolumeMountUnknown
	}
	return value, ""
}
