// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// sign signs report bytes with this node's command identity.
func (r *Runtime) sign(bytes []byte) []byte {
	return ed25519.Sign(r.commandIdentity().Private, bytes)
}

// report sends one signed node report (value, already stamped and signed)
// as management method and requires its command to be applied. A transport
// or reply error is returned as is; a command that did not apply returns
// rejected, the feature's own error (R18 S5).
func (r *Runtime) report(ctx context.Context, method string, value any, rejected error) (cluster.ManagementReply, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return cluster.ManagementReply{}, err
	}
	return r.reportRaw(ctx, method, raw, rejected)
}

// reportRaw is report for a value the caller already encoded.
func (r *Runtime) reportRaw(ctx context.Context, method string, raw []byte, rejected error) (cluster.ManagementReply, error) {
	reply, err := r.appCall(ctx, method, raw)
	if err != nil {
		return reply, err
	}
	if reply.Committed == nil {
		return reply, rejected
	}
	if res := reply.Committed.Result; res.Code == state.NotMet {
		// The leader says which condition does not hold (root problem 5).
		return reply, fmt.Errorf("%w: %s", rejected, res.Reason)
	} else if res.Code != state.Applied {
		return reply, rejected
	}
	return reply, nil
}
