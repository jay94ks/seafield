// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vps"
	"strings"
	"time"
	"unicode/utf8"

	"context"
	"github.com/jay94ks/seafield/internal/cluster"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// QueryVPS reads the VPS provider accounts (system administrators).
func (c Client) QueryVPS(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSQuery) (control.VPSPage, error) {
	r, err := call(ctx, c, target, session, api.VPSMethod, q)
	return r.Page, err
}

// QueryVPSOffer asks the target, which must be a current voter, to read
// what an account's vendor sells now. It changes nothing.
func (c Client) QueryVPSOffer(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSOfferQuery) (control.VPSOffer, error) {
	if !q.Valid() {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Offer: &q})
	if err != nil {
		return control.VPSOffer{}, err
	}
	if r.Offer == nil || r.Offer.Account != q.Account {
		return control.VPSOffer{}, sfcp.ErrFrame
	}
	return *r.Offer, nil
}

// QueryVPSStatus reads the leader's live cost watch through target.
func (c Client) QueryVPSStatus(ctx context.Context, target sfcp.Peer, session access.Session) (api.VPSReply, error) {
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Status: true})
	if err != nil {
		return api.VPSReply{}, err
	}
	if r.Status == nil {
		return api.VPSReply{}, sfcp.ErrFrame
	}
	return r, nil
}

var _ = define(api.VPSMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.VPSQuery) (api.VPSReply, string) {
	page, err := s.Policy.VPSPage(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return api.VPSReply{}, "denied"
	}
	reply := api.VPSReply{Page: page, RootRevision: view.State.Object(control.VPSKey).Revision}
	if q.Offer != nil {
		if s.VPSOfferReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		offer, err := s.VPSOfferReader(ctx, session, *q.Offer)
		var refused *vps.Refused
		if errors.As(err, &refused) {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseProviderRefused, Reason: clipReason(refused.Reason)})
			return api.VPSReply{}, refuse("unavailable", refused.Class)
		}
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		reply.Offer = &offer
	}
	if q.Status {
		if s.VPSStatusReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		status, err := s.VPSStatusReader(ctx)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		reply.Status = &status
	}
	if q.Logs != nil {
		if !q.Logs.Valid() {
			return api.VPSReply{}, "invalid"
		}
		if s.VPSLogsReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		logs, err := s.VPSLogsReader(ctx, session.User, *q.Logs)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		if logs.Error != "" {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseProviderRefused, Reason: clipReason("vps logs: " + logs.Error)})
			return api.VPSReply{}, "unavailable"
		}
		reply.Logs = &logs
	}
	// A root login and a leader action: each is its own operation, so a
	// credential limited to "vps" reads cannot do them.
	if q.Login != nil && s.Policy.VPSAllowed(view.State, session, time.Now().Unix(), "vps-login") != nil || q.RetryJoin != nil && s.Policy.VPSAllowed(view.State, session, time.Now().Unix(), "vps-retry-join") != nil {
		return api.VPSReply{}, "denied"
	}
	if q.Login != nil {
		if !q.Login.Valid() {
			return api.VPSReply{}, "invalid"
		}
		if s.VPSLoginReader == nil {
			return api.VPSReply{}, "unavailable"
		}
		login, err := s.VPSLoginReader(ctx, session.User, *q.Login)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		if login.Error != "" {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseProviderRefused, Reason: clipReason("vps login: " + login.Error)})
			return api.VPSReply{}, "unavailable"
		}
		reply.Login = &login
	}
	if q.RetryJoin != nil {
		if !q.RetryJoin.Valid() {
			return api.VPSReply{}, "invalid"
		}
		if s.VPSJoinRetrier == nil {
			return api.VPSReply{}, "unavailable"
		}
		retry, err := s.VPSJoinRetrier(ctx, session.User, *q.RetryJoin)
		if err != nil {
			return api.VPSReply{}, "unavailable"
		}
		if retry.Error != "" {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseProviderRefused, Reason: clipReason("vps retry-join: " + retry.Error)})
			return api.VPSReply{}, "unavailable"
		}
		reply.RetryJoin = &retry
	}
	return reply, "ok"
})

// QueryVPSLogin asks target to have the leader read an installing managed
// server's vendor SSH login (system administrators).
func (c Client) QueryVPSLogin(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSServerQuery) (control.VPSLogin, error) {
	if !q.Valid() {
		return control.VPSLogin{}, sfcp.ErrAdmission
	}
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Login: &q})
	if err != nil {
		return control.VPSLogin{}, err
	}
	if r.Login == nil || r.Login.Name != q.Name {
		return control.VPSLogin{}, sfcp.ErrFrame
	}
	return *r.Login, nil
}

// RetryVPSJoin asks target to have the leader run a server's SSH install
// and join step now (system administrators).
func (c Client) RetryVPSJoin(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSServerQuery) (control.VPSRetryJoin, error) {
	if !q.Valid() {
		return control.VPSRetryJoin{}, sfcp.ErrAdmission
	}
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{RetryJoin: &q})
	if err != nil {
		return control.VPSRetryJoin{}, err
	}
	if r.RetryJoin == nil || r.RetryJoin.Name != q.Name {
		return control.VPSRetryJoin{}, sfcp.ErrFrame
	}
	return *r.RetryJoin, nil
}

// QueryVPSLogs asks target to have the leader read a VPS server's sfcd log
// over SSH (system administrators).
func (c Client) QueryVPSLogs(ctx context.Context, target sfcp.Peer, session access.Session, q control.VPSLogsQuery) (control.VPSLogs, error) {
	if !q.Valid() {
		return control.VPSLogs{}, sfcp.ErrAdmission
	}
	r, err := call(ctx, c, target, session, api.VPSMethod, control.VPSQuery{Logs: &q})
	if err != nil {
		return control.VPSLogs{}, err
	}
	if r.Logs == nil || r.Logs.Name != q.Name {
		return control.VPSLogs{}, sfcp.ErrFrame
	}
	return *r.Logs, nil
}

// clipReason keeps a refusal reason within api.MaxRefusalReason bytes, on
// one line.
func clipReason(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
	for len(s) > api.MaxRefusalReason {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}
