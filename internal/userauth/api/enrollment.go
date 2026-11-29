// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// R09 2d: enroll-admin, initial-credential-profile, initial-credential-stage
// and initial-credential-observe (devel/refactor/09-request-reply-union.md).

// EnrollQuery enrolls the first administrator. UserKey is the bootstrap key
// that signs the request (EnrollmentBytes) instead of a session.
type EnrollQuery struct {
	UserKey    [32]byte
	Enrollment control.Enrollment
}

func (q EnrollQuery) Valid() bool { return q.UserKey != ([32]byte{}) }

// EnrollReply is the enrollment's committed result. RootRevision is the
// result's revision when this request committed it, 0 when it was already
// committed.
type EnrollReply struct {
	Result       state.Result
	RootRevision uint64 `json:",omitempty"`
}

// EnrollAdminMethod is sent without a session; serve answers it (enroll).
var EnrollAdminMethod = Method[EnrollQuery, EnrollReply]{Name: "enroll-admin"}
