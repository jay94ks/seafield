// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"

	"github.com/jay94ks/seafield/internal/sfcp"
)

func EnrollmentBytes(cluster, key, challenge [32]byte, body []byte) []byte {
	b := append([]byte("sfc-admin-enrollment-1\x00"), cluster[:]...)
	b = append(b, key[:]...)
	b = append(b, challenge[:]...)
	return append(b, body...)
}

// EnrollAdminMethod is sent without a session; serve answers it (enroll).
var _ = defineSessionless(api.EnrollAdminMethod)

func (c Client) Enroll(ctx context.Context, target sfcp.Peer, intent control.Enrollment, private ed25519.PrivateKey) (api.EnrollReply, error) {
	if c.Self == nil || len(private) != ed25519.PrivateKeySize {
		return api.EnrollReply{}, sfcp.ErrAdmission
	}
	var anchor [32]byte
	copy(anchor[:], private.Public().(ed25519.PublicKey))
	if _, err := intent.Command(anchor); err != nil {
		return api.EnrollReply{}, err
	}
	body, err := sessionlessRequest(api.EnrollAdminMethod, api.EnrollQuery{UserKey: anchor, Enrollment: intent})
	if err != nil {
		return api.EnrollReply{}, err
	}
	reply, _, err := c.exchange(ctx, target, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Signature: ed25519.Sign(private, EnrollmentBytes(c.Cluster, c.Self.Public, conn.PeerChallenge(), body))}, nil
	}, true)
	if err != nil {
		return api.EnrollReply{}, err
	}
	out, ok := replyData[api.EnrollReply](reply)
	if !ok || out.Result.Index == 0 {
		return api.EnrollReply{}, sfcp.ErrFrame
	}
	return out, nil
}

func (s Service) enroll(ctx context.Context, view cluster.View, c access.Catalog, binding userBinding, r Request, envelope Envelope) Reply {
	reply := Reply{Schema: 1, Code: "denied"}
	q, ok := paramsOf(r, api.EnrollAdminMethod)
	if !ok || envelope.Session != nil || envelope.Relay != nil || q.UserKey != s.Policy.BootstrapKey || !ed25519.Verify(ed25519.PublicKey(s.Policy.BootstrapKey[:]), EnrollmentBytes(s.Policy.Cluster, binding.key, binding.challenge, envelope.Body), envelope.Signature) {
		return reply
	}
	command, err := q.Enrollment.Command(s.Policy.BootstrapKey)
	if err != nil {
		return reply
	}
	if result, found := view.State.LookupResult(command); found {
		return sessionlessReply(api.EnrollReply{Result: result})
	}
	if !c.AwaitingAdmin() {
		return reply
	}
	committed, err := s.Engine.Submit(ctx, command)
	if err != nil {
		reply.Code = cluster.ReplyUnavailable
		if errors.Is(err, cluster.ErrUnknown) {
			reply.Code = cluster.ReplyUnknown
		}
		return reply
	}
	return sessionlessReply(api.EnrollReply{Result: committed.Result, RootRevision: committed.Result.Revision})
}
