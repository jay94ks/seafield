// SPDX-License-Identifier: Apache-2.0

package api

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Reply codes (Reply.Code). The strings are the ones sfcd has always sent.
const (
	CodeOK          = "ok"
	CodeDenied      = "denied"
	CodeInvalid     = "invalid"
	CodeConflict    = "conflict"
	CodeUnavailable = "unavailable"
	CodeMissing     = "missing"
	CodeExpired     = "expired"
	CodeNotLeader   = "not-leader"
	CodeUnknown     = "unknown"
)

// Refusal codes (Refusal.Reason's code word): which check refused. A
// client shows them; it never decides anything on them.
const (
	// Session checks (devel/design/diagnostics.md C2).
	RefuseSessionInvalid     = "SESSION_INVALID"     // not signed by a current issuer of this cluster
	RefuseSessionRevoked     = "SESSION_REVOKED"     // logged out or revoked
	RefuseSessionExpired     = "SESSION_EXPIRED"     // past ExpiresAt by this server's clock
	RefuseSignedInFuture     = "SIGNED_IN_FUTURE"    // older servers' RefuseClockSkew for a time ahead
	RefuseClockSkew          = "CLOCK_SKEW"          // the signing computer's clock is off by more than the cluster's window (Skew)
	RefuseAccountChanged     = "ACCOUNT_CHANGED"     // account disabled or changed since login
	RefuseCredentialDisabled = "CREDENTIAL_DISABLED" // the login credential is disabled
	RefuseApprovalNeeded     = "APPROVAL_NEEDED"     // the node CLI policy wants a key approval
	RefuseRequestSignature   = "REQUEST_SIGNATURE"   // the request is not signed by the session key
	RefuseOperationStale     = "OPERATION_STALE"     // the change was signed too long ago by this server's clock
	// Permission checks.
	RefuseNoGrant   = "NO_GRANT"   // the account lacks a grant this read needs
	RefuseNotMember = "NOT_MEMBER" // the named server is not an installed member
	// Node cleanup: the named server has not been removed from the cluster
	// (remove it first), or its records could not be read to plan the
	// cleanup (Reason names the check).
	RefuseNodeNotRemoved  = "NODE_NOT_REMOVED"
	RefuseCleanupPlanning = "CLEANUP_PLANNING"
	// Target checks: the request names something that is not there (yet).
	RefuseNotFound   = "NOT_FOUND"   // the named record does not exist; told only to a session that may see it
	RefuseNotRunning = "NOT_RUNNING" // the container, registry or server exists but is not running yet (or any more); waiting may clear it
	RefuseSourceOff  = "SOURCE_OFF"  // the image source is turned off or removed; an administrator must turn it on again
	// Operation checks (told by the client from a ConditionFailed result).
	RefuseRevisionDiffers = "REVISION_DIFFERS" // the book changed since the change was prepared
	RefuseRecordChanged   = "RECORD_CHANGED"   // the record the change names changed
	// The change was read against the current revision but a condition it
	// needs does not hold; Reason is the cluster's own (state.NotMet).
	RefuseConditionNotMet = "CONDITION_NOT_MET"
	// An apps-book change was found Invalid; Reason names the check that
	// refused it, replayed on the answering server.
	RefuseAppsInvalid = "APPS_INVALID"
	// X10: the change uses a feature a cluster member does not have yet;
	// nothing was submitted.
	RefuseFeatureUnavailable = "FEATURE_UNAVAILABLE"
	// A root approval for a new recovery card was refused; Reason says why
	// (only local root on a voter is told).
	RefuseRecoveryApproval = "RECOVERY_APPROVAL"
	// A restart or standalone control could not be planned; Reason says
	// which check refused it. TASK_NOT_FOUND, APP_NOT_READY,
	// TASK_NOT_OBSERVED and TASK_CONTROL_BUSY name the check
	// (control.TaskControlRefusal); TASK_CONTROL is any other.
	RefuseTaskControl = "TASK_CONTROL"
	// A container read could not reach the server that runs it, or that
	// server's answer did not match the container; Reason says which and the
	// transport or admission error.
	RefuseOwnerUnreachable = "OWNER_UNREACHABLE"
	// A put-registry names a Volume that is still being created; Target
	// names it. Wait until its status is Ready.
	RefuseVolumeNotReady = "VOLUME_NOT_READY"
	// An external provider (a VPS vendor) refused or could not be read;
	// Reason names the vendor's code and what to do (for a refused source
	// address, the address to allow), and InputCode the fixed class
	// (PROVIDER_IP_DENIED, PROVIDER_AUTH, PROVIDER_UNREACHABLE, ...).
	RefuseProviderRefused = "PROVIDER_REFUSED"
	// RefuseLastLogin: the change would leave the account with no way to
	// log in.
	RefuseLastLogin = "LAST_LOGIN"
	// RefuseApprovalPlan: the secret approvals of a plan could not be
	// planned; Reason names the check and the secret, group or server.
	RefuseApprovalPlan = "APPROVAL_PLAN"
)

// Refusal says why a request was refused or is waiting, in a Reply that is
// not "ok". It never carries secret values. Old clients skip it (Reply is
// decoded leniently).
type Refusal struct {
	// Code is one of the Refuse* codes above.
	Code string
	// Reason is one line for a person.
	Reason string
	Target *RefusalTarget `json:",omitempty"`
	Wait   *RefusalWait   `json:",omitempty"`
	// Skew is the request's signing time minus this server's time, in
	// milliseconds, when a time check refused it.
	Skew int64 `json:",omitempty"`
}

// RefusalTarget is the record a refusal is about.
type RefusalTarget struct {
	Book   string `json:",omitempty"`
	Tenant string `json:",omitempty"`
	Kind   string `json:",omitempty"`
	Name   string `json:",omitempty"`
	Want   uint64 `json:",omitempty"`
	Have   uint64 `json:",omitempty"`
}

// RefusalWait is what a waiting answer waits on.
type RefusalWait struct {
	// On is op, node, lock, leader, clock, feature or approval.
	On    string
	ID    string `json:",omitempty"`
	Since string `json:",omitempty"` // RFC 3339
}

// MaxRefusalReason bounds Refusal.Reason.
const MaxRefusalReason = 256

// Valid checks the shape a client accepts; a refusal that fails it is
// dropped, not the reply.
func (r Refusal) Valid() bool {
	if r.Code == "" || len(r.Code) > 64 || len(r.Reason) > MaxRefusalReason || !utf8.ValidString(r.Reason) || strings.ContainsAny(r.Reason, "\r\n") {
		return false
	}
	for _, c := range r.Code {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Text is the refusal for a person: the reason, then the target, wait and
// clock difference in words.
func (r Refusal) Text() string {
	parts := []string{r.Code}
	if r.Reason != "" {
		parts[0] += ": " + r.Reason
	}
	if t := r.Target; t != nil {
		var where []string
		for _, s := range []string{t.Book, t.Tenant, t.Kind, t.Name} {
			if s != "" {
				where = append(where, s)
			}
		}
		s := strings.Join(where, " ")
		switch {
		case t.Have != 0:
			s += fmt.Sprintf(" (sent revision %d, now %d)", t.Want, t.Have)
		case t.Want != 0:
			s += fmt.Sprintf(" (sent revision %d)", t.Want)
		}
		if s != "" {
			parts = append(parts, "on "+strings.TrimSpace(s))
		}
	}
	if w := r.Wait; w != nil {
		s := "waiting on " + w.On
		if w.ID != "" {
			s += " " + w.ID
		}
		if w.Since != "" {
			s += " since " + w.Since
		}
		parts = append(parts, s)
	}
	if r.Skew != 0 {
		d := (time.Duration(r.Skew) * time.Millisecond).Abs().Round(100 * time.Millisecond)
		dir := "ahead of"
		if r.Skew < 0 {
			dir = "behind"
		}
		parts = append(parts, fmt.Sprintf("signed %s %s this server's clock", d, dir))
	}
	return strings.Join(parts, "; ")
}
