// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// delete-user: Payload access.UserDelete, Expected the account's revision.
// A system administrator deletes a turned-off account (access.DeleteUser).
const DeleteUserAction = "delete-user"

// deletedUserCredentials removes, in the delete-user entry, every builtin
// store record of the deleted account: password and token verifiers,
// compat verifiers and every recovery card seal, the current card's and any
// sealed but never installed or replaced one. Nothing else may name them
// any more, and the ID is never given again.
func (p Policy) deletedUserCredentials(s state.State, user string) (map[string][]byte, state.Code) {
	writes := map[string][]byte{}
	root := credentialsRoot{Schema: 1}
	if o := s.Object(CredentialsKey); o.Present {
		if canonical([]byte(o.Value), &root) != nil {
			return nil, state.Invalid
		}
	}
	for key, o := range s.Objects(CredentialsKey + "/") {
		if !o.Present {
			continue
		}
		var record credentials.BuiltinRecord
		if canonical([]byte(o.Value), &record) != nil || builtinCredentialKey(record.ID) != key {
			return nil, state.Invalid
		}
		if record.User == user {
			writes[key] = nil
			root.Count--
		}
	}
	if len(writes) == 0 {
		return writes, state.Applied
	}
	if root.Count < 0 {
		return nil, state.Invalid
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, state.Invalid
	}
	writes[CredentialsKey] = raw
	return writes, state.Applied
}

// catalogEvents records an account delete (user-deleted): the account's ID
// and name, the operator and the operation. No credential material.
func catalogEvents(p Policy, e EventInput, emit eventEmitter) error {
	if vpsCreateTimeoutEvents(e, emit) {
		return nil
	}
	if exportableEvents(p, e, emit) {
		return nil
	}
	if e.Action != DeleteUserAction || e.Origin == nil || !e.rootChanged() {
		return nil
	}
	var v access.UserDelete
	if canonical(e.Origin.Change.Payload, &v) != nil {
		return nil
	}
	before, err := p.Catalog(e.Before)
	if err != nil {
		return err
	}
	u, ok := before.User(v.User)
	if !ok {
		return nil
	}
	detail := e.Base
	eventReason(&detail, *e.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, "account "+u.Username+" (ID "+u.ID+") deleted"
	detail.Operation = e.Origin.RequestID
	emit("user-deleted", "cluster", eventlog.Target{}, detail)
	return nil
}

// UserLeftovers counts what an account made that a delete leaves behind:
// the records keep naming its ID (never given again) and stay until
// removed on their own. An account delete's plan shows them.
type UserLeftovers struct {
	Standalone, BuildUploads, BuildJobs int
}

func (l UserLeftovers) Total() int { return l.Standalone + l.BuildUploads + l.BuildJobs }

// UserLeftovers counts user's leftovers in s.
func (p Policy) UserLeftovers(s state.State, user string) (UserLeftovers, error) {
	var out UserLeftovers
	apps, err := p.Apps(s)
	if err != nil {
		return out, err
	}
	for _, e := range apps.entries {
		if e.Standalone != nil && e.Standalone.Creator == user && !(e.Inventory.Quiescent() && (e.Down != nil || e.Standalone.Cleanup != nil)) {
			out.Standalone++
		}
	}
	builds, err := p.ImageBuilds(s)
	if err != nil {
		return out, err
	}
	for _, r := range builds.Uploads {
		if r.Scope.Creator == user && !r.Closed {
			out.BuildUploads++
		}
	}
	for _, r := range builds.Jobs {
		if r.Origin.Session.User == user && !r.Deleted {
			out.BuildJobs++
		}
	}
	return out, nil
}

// UserDeletePlanQuery names the account a delete plan is for.
type UserDeletePlanQuery struct {
	User string
}

// UserDeletePlan is what deleting the account would do: its revision, why
// it would be refused now (Code, "" when it may be deleted) and what stays.
// Tombstones is how many deleted account IDs the cluster keeps now, of
// MaxTombstones (access.MaxDeletedUsers); a delete adds one.
type UserDeletePlan struct {
	Schema        uint8
	User          string
	Username      string
	Revision      uint64
	Code          string `json:",omitempty"`
	Leftovers     UserLeftovers
	Tombstones    int
	MaxTombstones int
}

// Delete plan refusal codes.
const (
	CodeUserEnabled           = "USER_ENABLED"
	CodeDeleteSelf            = "DELETE_SELF"
	CodeAccountTombstonesFull = "ACCOUNT_TOMBSTONES_FULL"
	// CodeUserIDRetired: no such account; its ID belonged to a deleted one
	// and is never given again (a new account takes another ID).
	CodeUserIDRetired = "USER_ID_RETIRED"
)

// ReadUserDeletePlan is a system administrator's plan for deleting q.User.
func (p Policy) ReadUserDeletePlan(s state.State, session access.Session, at int64, cluster buildinfo.Features, q UserDeletePlanQuery) (UserDeletePlan, error) {
	current, err := p.Current(s)
	if err != nil {
		return UserDeletePlan{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return UserDeletePlan{}, err
	}
	if c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil || !c.SystemAllowed(session.User) {
		return UserDeletePlan{}, access.ErrDenied
	}
	u, ok := c.User(q.User)
	if !ok {
		if c.UserIDRetired(q.User) {
			return UserDeletePlan{Schema: 1, User: q.User, Code: CodeUserIDRetired}, nil
		}
		return UserDeletePlan{}, access.ErrInvalid
	}
	plan := UserDeletePlan{Schema: 1, User: u.ID, Username: u.Username, Revision: u.Revision, Tombstones: c.DeletedUsers(), MaxTombstones: access.MaxDeletedUsers}
	switch {
	case u.ID == session.User:
		plan.Code = CodeDeleteSelf
	case u.Enabled:
		plan.Code = CodeUserEnabled
	case c.DeletedUsers() >= access.MaxDeletedUsers:
		plan.Code = CodeAccountTombstonesFull
	}
	if plan.Leftovers, err = current.UserLeftovers(s, u.ID); err != nil {
		return UserDeletePlan{}, err
	}
	return plan, nil
}
