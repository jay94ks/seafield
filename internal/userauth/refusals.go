// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/refusal"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Refusals keeps this server's recent refusals in memory only
// (devel/design/diagnostics.md C2): what was refused, when, for whom and
// why. It is read through the diagnostics-read grant (inspect topic
// refusals); nothing here goes to disk or Raft.
type Refusals struct {
	mu      sync.Mutex
	entries []RefusalEntry
	next    uint64
}

// RefusalRingSize is how many refusals a server keeps.
const RefusalRingSize = 256

// RefusalEntry is one kept refusal.
type RefusalEntry = api.RefusalEntry

// processRefusals is the one ring of this sfcd process.
var processRefusals = &Refusals{next: 1}

// RecentRefusals is this process's ring.
func RecentRefusals() *Refusals { return processRefusals }

func (r *Refusals) add(e RefusalEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = r.next
	r.next++
	if len(r.entries) == RefusalRingSize {
		copy(r.entries, r.entries[1:])
		r.entries = r.entries[:RefusalRingSize-1]
	}
	r.entries = append(r.entries, e)
}

// After returns the kept refusals with Seq > after, oldest first, and
// whether older ones after the cursor were already dropped.
func (r *Refusals) After(after uint64) ([]RefusalEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	gap := len(r.entries) > 0 && after > 0 && r.entries[0].Seq > after+1
	out := []RefusalEntry{}
	for _, e := range r.entries {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out, gap
}

// record keeps a refused typed request and logs it as a debug line.
func record(method, actor, code string, refusal *api.Refusal) {
	e := RefusalEntry{At: time.Now().UTC().Format(time.RFC3339Nano), Method: method, Actor: actor, Code: code, Refusal: refusal}
	processRefusals.add(e)
	text := code
	if refusal != nil {
		text += " " + refusal.Text()
	}
	logsub.Debugf(logsub.Diag, "refused %s for %q: %s", method, actor, text)
}

type refusalKey struct{}

type refusalHolder struct {
	r *api.Refusal
	// verified is set once the request's signature verified, so the
	// recorded actor is the one who signed it.
	verified bool
}

// requestVerified marks the running request as signed by its session.
func requestVerified(ctx context.Context) {
	if h, ok := ctx.Value(refusalKey{}).(*refusalHolder); ok {
		h.verified = true
	}
}

// signedAheadRefusal explains a time signed at more than the cluster's
// clock skew window (seconds) ahead of now (both in seconds).
func signedAheadRefusal(at, now, window int64) api.Refusal {
	return api.Refusal{Code: api.RefuseClockSkew, Reason: fmt.Sprintf("clock skew: this change was signed by a computer whose clock is %ds ahead of this server's, and the cluster allows %ds; fix that computer's clock and prepare it again", at-now, window), Skew: (at - now) * 1000}
}

// withRefusals gives run a place to say why it refused.
func withRefusals(ctx context.Context) (context.Context, *refusalHolder) {
	h := &refusalHolder{}
	return context.WithValue(ctx, refusalKey{}, h), h
}

// refuseBecause records why the running method is about to refuse; the
// reply carries it when run returns a code other than "ok".
func refuseBecause(ctx context.Context, r api.Refusal) {
	if h, ok := ctx.Value(refusalKey{}).(*refusalHolder); ok && r.Valid() {
		h.r = &r
	}
}

// sessionRefusal explains a session VerifySession refused.
func sessionRefusal(c access.Catalog, s access.Session, cluster [32]byte, issuer access.Issuer, now int64) *api.Refusal {
	kind, skew := c.ExplainSession(s, cluster, issuer, now)
	r := api.Refusal{}
	switch kind {
	case access.SessionRevoked:
		r.Code, r.Reason = api.RefuseSessionRevoked, "this login was revoked or logged out; log in again"
	case access.SessionExpired:
		r.Code, r.Reason = api.RefuseSessionExpired, "this login has expired; log in again"
	case access.SessionInFuture:
		r.Code, r.Reason, r.Skew = api.RefuseClockSkew, fmt.Sprintf("clock skew: this login was issued by a server whose clock is %ds ahead of this one's, and the cluster allows %ds; fix the servers' clocks", skew, c.ClockSkew()), skew*1000
	case access.SessionAccountChanged:
		r.Code, r.Reason = api.RefuseAccountChanged, "the account was disabled or changed since this login; log in again"
	case access.SessionCredentialDisabled:
		r.Code, r.Reason = api.RefuseCredentialDisabled, "the key or credential of this login is disabled"
	case access.SessionApprovalNeeded:
		r.Code, r.Reason = api.RefuseApprovalNeeded, "the node CLI policy needs this login approved with the account key"
	default:
		r.Code, r.Reason = api.RefuseSessionInvalid, "the login is not valid for this cluster"
	}
	return &r
}

// diagnosticsRefusal explains a refused diagnostics read of node: the
// account has no diagnostics-read grant for it, or it is not a member.
func diagnosticsRefusal(ctx context.Context, s Service, view cluster.View, session access.Session, node string) {
	current, err := s.Policy.Current(view.State)
	if err != nil {
		return
	}
	target := &api.RefusalTarget{Book: control.DiagnosticsReadKey, Name: node}
	if current.AuthorizeDiagnosticsRead(view.State, session, time.Now().Unix(), node) != nil {
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNoGrant, Reason: "this account has no diagnostics-read grant for this server (sfcli diagnostics grant)", Target: target})
		return
	}
	refuseBecause(ctx, api.Refusal{Code: api.RefuseNotMember, Reason: "this server is not an installed member of the cluster", Target: &api.RefusalTarget{Kind: "node", Name: node}})
}

// OperationRefusal explains a ConditionFailed result of op on the client
// side, from what the client signed and the revision the server answered
// (devel/design/diagnostics.md C2). Nothing new travels or is stored: the
// result already carries the book's current revision. It is nil for any
// other result.
func OperationRefusal(op control.UserOperation, r state.Result) *api.Refusal {
	if r.Code == state.RegistryVolumeNotReady {
		out := &api.Refusal{Code: api.RefuseVolumeNotReady, Reason: "the registry's Volume is still being created; wait until its status is Ready, then create the registry again"}
		var q control.RegistryPut
		if json.Unmarshal(op.Change.Payload, &q) == nil && q.Spec.Volume.ID != "" {
			out.Target = &api.RefusalTarget{Tenant: q.Spec.Volume.Tenant, Kind: "volume", Name: q.Spec.Volume.ID}
		}
		return out
	}
	if r.Code == state.NotMet {
		code := api.RefuseConditionNotMet
		if r.ReasonCode != "" {
			code = r.ReasonCode // the cluster's own (state-refusal-codes)
		} else if c, ok := refusal.Lookup(r.Reason); ok {
			code = c
		}
		return &api.Refusal{Code: code, Reason: r.Reason, Target: &api.RefusalTarget{Book: control.CommandKey(op.Change.Action)}}
	}
	if r.Code != state.ConditionFailed {
		return nil
	}
	book := control.CommandKey(op.Change.Action)
	if op.RootRevision != r.Revision {
		return &api.Refusal{Code: api.RefuseRevisionDiffers, Reason: "the book changed after this change was prepared; read it again and prepare a new change", Target: &api.RefusalTarget{Book: book, Want: op.RootRevision, Have: r.Revision}}
	}
	return &api.Refusal{Code: api.RefuseRecordChanged, Reason: "the record this change names changed or no longer matches; read it again", Target: &api.RefusalTarget{Book: book, Want: op.Change.Expected}}
}

// Page is topic refusals after the cursor: entries oldest first while
// their JSON fits maxBytes (at least one), the cursor for the next page,
// and whether entries were dropped (Gap) or left for the next page (More).
func (r *Refusals) Page(after uint64, maxBytes int) api.InspectRefusals {
	entries, gap := r.After(after)
	out := api.InspectRefusals{Schema: 1, Entries: []api.RefusalEntry{}, Next: after, Gap: gap}
	size := 0
	for _, e := range entries {
		raw, err := json.Marshal(e)
		if err != nil {
			continue
		}
		if len(out.Entries) > 0 && size+len(raw)+1 > maxBytes {
			out.More = true
			break
		}
		size += len(raw) + 1
		out.Entries = append(out.Entries, e)
		out.Next = e.Seq
	}
	return out
}

// containerTargetRefusal explains a container selection that found no
// running container: nothing matches it (yet), or the match has not
// started. Both errors come only after the session was allowed to read
// the tenant. It is nil for any other error.
func containerTargetRefusal(err error, tenant string, sel containerops.Selection) *api.Refusal {
	target := &api.RefusalTarget{Tenant: tenant, Kind: "app", Name: sel.App}
	if sel.Standalone != "" {
		target.Kind, target.Name = "standalone", sel.Standalone
	}
	switch {
	case errors.Is(err, containerops.ErrNotRunning):
		return &api.Refusal{Code: api.RefuseNotRunning, Reason: "the container has not started yet (or has stopped); wait until its status is running", Target: target}
	case errors.Is(err, containerops.ErrNoService):
		return &api.Refusal{Code: api.RefuseNotFound, Reason: "this app has no service of that name; check the service names in its app.yaml", Target: target}
	case errors.Is(err, containerops.ErrNoContainer):
		return &api.Refusal{Code: api.RefuseNotFound, Reason: "no container matches this name yet; if it was just applied, wait until it is placed", Target: target}
	}
	return nil
}

// shortReason fits s into a Refusal reason: one line, at most
// api.MaxRefusalReason bytes, cut on a rune boundary.
func shortReason(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= api.MaxRefusalReason {
		return s
	}
	cut := api.MaxRefusalReason
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// notMember explains a plan for a server that is not an installed member,
// to the cluster administrator who asked for it (control.ErrNotFullMember).
func notMember(ctx context.Context, err error, node string) {
	if errors.Is(err, control.ErrNotFullMember) {
		refuseBecause(ctx, api.Refusal{Code: api.RefuseNotMember, Reason: "this server is not an installed member of the cluster (sfcli node list)", Target: &api.RefusalTarget{Kind: "node", Name: node}})
	}
}

// ReasonCode is the closed code of a NotMet receipt's reason: the one the
// receipt carries (state-refusal-codes), else the code its text is registered
// under (a receipt written before it). sfcli and the web daemon show it next
// to the reason; nothing decides on it.
func ReasonCode(r state.Result) string {
	if r.Code != state.NotMet {
		return ""
	}
	if r.ReasonCode != "" {
		return r.ReasonCode
	}
	code, _ := refusal.Lookup(r.Reason)
	return code
}
