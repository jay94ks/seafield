// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (s Service) ownTicket(t *api.Ticket) bool {
	return t != nil && s.Self != nil && t.Schema == 1 && t.Cluster == s.Policy.Cluster && t.Issuer == s.Self.Public && t.User != "" && ed25519.Verify(ed25519.PublicKey(s.Self.Public[:]), ticketBytes(*t), t.Signature)
}

// recordLogin notes the outcome of a login whose ticket this node issued.
// An "unavailable" (or other non-judgment) reply is not an attempt result.
func (s Service) recordLogin(t *api.Ticket, hint *loginlog.Client, source string, reply Reply, reason string) {
	if s.LoginRecorder == nil || !s.ownTicket(t) {
		return
	}
	r := loginlog.Record{User: t.User, Username: t.Username, Method: t.AuthMethod, Credential: t.Credential, Source: source}
	if r.Method == "" {
		r.Method = access.PrivateKey
	}
	if hint != nil && hint.Valid() {
		r.Client = *hint
	}
	session, ok := replyData[access.Session](reply)
	switch {
	case reply.Code == "ok" && ok:
		r.OK, r.Session, r.ExpiresAt, r.AccountRevision, r.CredentialRevision = true, session.ID, session.ExpiresAt, session.AccountRevision, session.CredentialRevision
	case reply.Code == cluster.ReplyDenied:
		r.Reason = reason
	case slices.Contains(loginlog.Reasons, reply.Code):
		// A refusal after the proof held says why.
		r.Reason = reply.Code
	default:
		return
	}
	s.LoginRecorder(r)
}

var (
	_ = define(api.LoginRecordsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.LoginRecordsQuery) (api.LoginRecordsReply, string) {
		if s.LoginRecords == nil {
			return api.LoginRecordsReply{}, "unavailable"
		}
		page, err := s.LoginRecords(ctx, view, session, loginlog.Query{User: session.User, After: q.After, Limit: q.Limit})
		if err != nil {
			if errors.Is(err, loginlog.ErrInvalid) {
				return api.LoginRecordsReply{}, "denied"
			}
			return api.LoginRecordsReply{}, "unavailable"
		}
		out := api.LoginRecordsReply{Page: page}
		if s.Credentials != nil && s.Self != nil {
			catalog, err := s.Policy.Catalog(view.State)
			if u, ok := catalog.User(session.User); err == nil && ok {
				left, max := s.Credentials.AttemptsLeft(u.Username, time.Now())
				out.Budget = &api.LoginBudget{Left: left, Max: max}
			}
		}
		return out, "ok"
	})
	_ = define(api.OwnSessionsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, _ api.NoParams) (loginlog.Page, string) {
		return s.openSessions(ctx, view, session, session.User)
	})
	_ = define(api.UserSessionsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.UserSessionsQuery) (loginlog.Page, string) {
		if _, ok := s.systemAdmin(view, session); !ok {
			return loginlog.Page{}, "denied"
		}
		return s.openSessions(ctx, view, session, q.User)
	})
)

// LoginRecords reads the caller's own recent logins across the cluster,
// newest first.
func (c Client) LoginRecords(ctx context.Context, peer sfcp.Peer, session access.Session, after string, limit int) (loginlog.Page, *api.LoginBudget, error) {
	r, err := call(ctx, c, peer, session, api.LoginRecordsMethod, api.LoginRecordsQuery{After: after, Limit: limit})
	if err != nil {
		return loginlog.Page{}, nil, err
	}
	if len(r.Page.Items) > limit {
		return loginlog.Page{}, nil, sfcp.ErrFrame
	}
	for _, rec := range r.Page.Items {
		if !rec.Valid() || rec.User != session.User {
			return loginlog.Page{}, nil, sfcp.ErrFrame
		}
	}
	return r.Page, r.Budget, nil
}

type loginClientKey struct{}

// WithLoginClient attaches the client's own description to the logins sent
// with ctx (CredentialLogin, KeyLogin). sfcd keeps it beside the record as
// a hint; it grants nothing.
func WithLoginClient(ctx context.Context, c loginlog.Client) context.Context {
	return context.WithValue(ctx, loginClientKey{}, c)
}

// LoginClientFrom is the hint WithLoginClient attached to ctx, if any.
func LoginClientFrom(ctx context.Context) *loginlog.Client {
	c, ok := ctx.Value(loginClientKey{}).(loginlog.Client)
	if !ok || c == (loginlog.Client{}) || !c.Valid() {
		return nil
	}
	return &c
}

// openSessions lists an account's sessions that may still be open: its
// successful logins of the last session lifetime that are not expired,
// revoked, or outdated by an account or credential change. A server that
// did not answer is in Missing, and its sessions may be absent.
func (s Service) openSessions(ctx context.Context, view cluster.View, session access.Session, user string) (loginlog.Page, string) {
	if s.LoginRecords == nil {
		return loginlog.Page{}, "unavailable"
	}
	catalog, err := s.Policy.Catalog(view.State)
	if err != nil {
		return loginlog.Page{}, "unavailable"
	}
	now := time.Now()
	oldest := now.Add(-time.Duration(access.MaxSessionSeconds)*time.Second - time.Minute).UnixMilli()
	out := loginlog.Page{Items: []loginlog.Record{}}
	q := loginlog.Query{User: user, Limit: loginlog.MaxPage}
	for range 8 {
		page, err := s.LoginRecords(ctx, view, session, q)
		if err != nil {
			return loginlog.Page{}, "unavailable"
		}
		out.Missing = append(out.Missing, page.Missing...)
		done := page.Next == ""
		for _, r := range page.Items {
			if r.At < oldest {
				done = true
				break
			}
			if r.OK && r.ExpiresAt > now.Unix() && catalog.SessionLive(r.User, r.Session, r.Credential, r.AccountRevision, r.CredentialRevision) {
				out.Items = append(out.Items, r)
			}
		}
		if done {
			break
		}
		q.After = page.Next
	}
	slices.Sort(out.Missing)
	out.Missing = slices.Compact(out.Missing)
	return out, "ok"
}

// OwnSessions reads the caller's sessions that may still be open, newest
// first (from login records; see Service.openSessions).
func (c Client) OwnSessions(ctx context.Context, peer sfcp.Peer, session access.Session) (loginlog.Page, error) {
	p, err := call(ctx, c, peer, session, api.OwnSessionsMethod, api.NoParams{})
	if err != nil {
		return loginlog.Page{}, err
	}
	if len(p.Items) > 8*loginlog.MaxPage {
		return loginlog.Page{}, sfcp.ErrFrame
	}
	for _, r := range p.Items {
		if !r.Valid() || !r.OK || r.User != session.User {
			return loginlog.Page{}, sfcp.ErrFrame
		}
	}
	return p, nil
}

// UserSessions reads the open sessions of another account (system
// administrator).
func (c Client) UserSessions(ctx context.Context, peer sfcp.Peer, session access.Session, user string) (loginlog.Page, error) {
	p, err := call(ctx, c, peer, session, api.UserSessionsMethod, api.UserSessionsQuery{User: user})
	if err != nil {
		return loginlog.Page{}, err
	}
	if len(p.Items) > 8*loginlog.MaxPage {
		return loginlog.Page{}, sfcp.ErrFrame
	}
	for _, r := range p.Items {
		if !r.Valid() || !r.OK || r.User != user {
			return loginlog.Page{}, sfcp.ErrFrame
		}
	}
	return p, nil
}
