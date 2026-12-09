// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/recoverycard"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// localRoot is the credential source of root on this node's own
// management socket: the kernel's peer UID, not anything the client says.
const localRoot = "unix-uid:0"

// recoveryApprove is one root approval for a new card (`sfcli recovery
// approve` on a voter). The approval that reaches the majority of voters
// makes the new card on this node and returns it to root, once.
func (s Service) recoveryApprove(ctx context.Context, _ access.Catalog, q api.RecoveryApproveQuery, remote string) Reply {
	denied := Reply{Schema: 1, Code: "denied"}
	if remote != localRoot || s.RecoveryReporter == nil {
		return denied
	}
	why := func(reason string) Reply {
		return Reply{Schema: 1, Code: "denied", Refusal: &api.Refusal{Code: api.RefuseRecoveryApproval, Reason: reason}}
	}
	view, err := s.authenticationView(ctx)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return why("this node cannot read the cluster policy")
	}
	c, err := p.Catalog(view.State)
	if err != nil {
		return why("this node cannot read the account catalog")
	}
	if !c.RecoveryCards() && !s.recoveryCardsAvailable() {
		return why("recovery cards are not usable yet: every member needs account-recovery-cards-v1")
	}
	members, err := p.Members(view.State)
	if err != nil {
		return why("this node cannot read the members")
	}
	voters := members.SessionIssuers()
	if !slices.Contains(voters, s.Self.Public) {
		return why("this node is not a voter: run the command on a voter")
	}
	var u access.User
	var found bool
	if q.Username != "" {
		u, found = c.Username(q.Username)
	} else {
		u, found = c.RecoveryRequestOwner(q.Request)
	}
	switch {
	case !found && q.Username == "":
		return why("no open request has this ID (it expired or was replaced): start one with sfcli recovery approve USER")
	case !found:
		return why("no account has this name")
	case u.AutomationOnly:
		return why("automation accounts have no recovery card: delete and recreate the account")
	}
	now := time.Now()
	reply := api.RecoveryApproveReply{Username: u.Username, CardState: "none", Needed: len(voters)/2 + 1}
	for _, v := range u.Credentials {
		if v.Method == access.RecoveryCard && v.Recovery != nil {
			reply.CardSerial = recoverycard.ShortSerial(v.Recovery.Serial)
			switch {
			case v.Recovery.Locked:
				reply.CardState = "locked"
			case !v.Enabled:
				reply.CardState = "suspended"
			default:
				reply.CardState = "active"
			}
		}
	}
	r := u.RecoveryRequest
	var already bool
	reply.Request, reply.RequestAt, reply.Approvals, already, err = approvalRequest(q, r, now.Unix(), voters, s.Self.Public)
	switch {
	case errors.Is(err, errRequestGone):
		return why("this request expired or was replaced: start one with sfcli recovery approve USER")
	case errors.Is(err, errRequestRaced):
		return Reply{Schema: 1, Code: "conflict"} // another voter opened one since the preview: run it again
	case err != nil:
		return Reply{Schema: 1, Code: "unavailable"}
	case already:
		out := sessionlessReply(reply)
		out.Code = "already-approved"
		return out
	}
	if q.DryRun {
		return sessionlessReply(reply)
	}
	report := control.RecoveryReport{Kind: control.RecoveryApprove, User: u.ID, Request: reply.Request}
	a := access.RecoveryApproval{User: u.ID, Request: reply.Request, At: now.Unix(), Approver: s.Self.Public}
	var next recoverycard.Card
	defer next.Destroy()
	if c.WithCredentialRevisions().WithRecoveryCards().RecoveryApprovalWouldIssue(a, voters) {
		if next, err = recoverycard.New(rand.Reader); err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		var id [6]byte
		if _, err = rand.Read(id[:]); err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		credential := "card-" + hex.EncodeToString(id[:])
		ref, err := s.Credentials.SealRecoveryCard(ctx, p.Cluster, u.ID, credential, next, now)
		if err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		report.Next = &access.Credential{ID: credential, Method: access.RecoveryCard, VerifierRef: ref, Enabled: true, Recovery: &access.RecoveryState{Serial: next.Serial, IssuedAt: now.Unix()}}
	}
	code, err := s.RecoveryReporter(ctx, report)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	if code != state.Applied {
		return Reply{Schema: 1, Code: "conflict"} // another approval landed first: run it again
	}
	reply.Approvals++
	if report.Next != nil {
		reply.Issued = true
		reply.Card = &api.RecoveryCardSheet{Serial: next.Serial, IssuedAt: report.Next.Recovery.IssuedAt, Values: next.Values}
	}
	return sessionlessReply(reply)
}

// recoveryCardsAvailable: the catalog may still have cards off while every
// member already has the feature; the first recovery report turns them on.
func (s Service) recoveryCardsAvailable() bool {
	return s.Engine != nil
}

// RecoveryApprove sends one root approval to this node's management
// socket (target is the local node). The reply's Code is ok, or
// already-approved (Data still says where the request stands), conflict
// (run it again), or denied.
func (c Client) RecoveryApprove(ctx context.Context, target sfcp.Peer, q api.RecoveryApproveQuery) (api.RecoveryApproveReply, string, error) {
	body, err := sessionlessRequest(api.RecoveryApproveMethod, q)
	if err != nil {
		return api.RecoveryApproveReply{}, "", err
	}
	reply, _, err := c.exchange(ctx, target, func(*sfcp.Session) (Envelope, error) { return Envelope{Body: body}, nil }, false)
	if err != nil {
		return api.RecoveryApproveReply{}, "", err
	}
	out, ok := replyData[api.RecoveryApproveReply](reply)
	if !ok && (reply.Code == "ok" || reply.Code == "already-approved") {
		return api.RecoveryApproveReply{}, reply.Code, sfcp.ErrFrame
	}
	return out, reply.Code, nil
}

var (
	errRequestGone  = errors.New("recovery request expired or replaced")
	errRequestRaced = errors.New("another recovery request opened")
)

// approvalRequest is the request an approval counts toward: the live one
// (with its voter approvals so far, and whether self is among them), the
// ID a USER preview proposed when none is live (so the ID the operator saw
// is the one the other voters join), or a new ID. --request-id alone joins
// only the live request with that ID.
func approvalRequest(q api.RecoveryApproveQuery, r *access.RecoveryRequest, now int64, voters [][32]byte, self [32]byte) (id string, at int64, approvals int, already bool, err error) {
	live := r != nil && now >= r.At && now-r.At <= access.RecoveryRequestSeconds
	switch {
	case q.Request != "" && q.Username == "" && (!live || r.ID != q.Request):
		return "", 0, 0, false, errRequestGone
	case q.Request != "" && live && r.ID != q.Request:
		return "", 0, 0, false, errRequestRaced
	case live:
		for _, k := range r.Approvers {
			if slices.Contains(voters, k) {
				approvals++
			}
		}
		return r.ID, r.At, approvals, slices.Contains(r.Approvers, self), nil
	case q.Request != "":
		if b, err := hex.DecodeString(strings.TrimPrefix(q.Request, "r")); err != nil || len(b) != 8 || q.Request[0] != 'r' || strings.ToLower(q.Request) != q.Request {
			return "", 0, 0, false, errRequestGone
		}
		return q.Request, now, 0, false, nil
	}
	var b [8]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", 0, 0, false, err
	}
	return "r" + hex.EncodeToString(b[:]), now, 0, false, nil
}
