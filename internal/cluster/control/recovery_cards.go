// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// Recovery card reports (devel/design/credential-recovery-cards.md). Both
// are node reports on CatalogKey, signed by a current voter:
//
//   - "attempt": the voter checked one answer against the sealed cells
//     (recovery-answer, no login). It is written before the answer is
//     returned, so the failure count is cluster-wide and two answers raced
//     on one card resolve by the card's Revision.
//   - "approve": root on that voter ran `sfcli recovery approve` on its own
//     management socket (uid 0). The approval that reaches a majority of
//     voters carries the new card.
//
// Neither carries a cell value: a new card's cells are already sealed in
// the builtin store (credential-store-report "put") under Next.VerifierRef.
type RecoveryReport struct {
	Schema              uint8
	Kind                string // "attempt" | "approve"
	Cluster             [32]byte
	Epoch, RootRevision uint64
	Reporter            [32]byte
	// At is the proposal time (unix seconds), checked against the clock
	// when admitted (access.Recent, the cluster clock skew window); the FSM reads no clock.
	At int64

	User string
	// Card and CardRevision name the card answered (attempt).
	Card         string `json:",omitempty"`
	CardRevision uint64 `json:",omitempty"`
	Ok           bool   `json:",omitempty"`
	// Request names the root request (approve).
	Request string `json:",omitempty"`
	// Next is the new card: a right answer's replacement, or the card of
	// the approval that reaches the majority.
	Next      *access.Credential `json:",omitempty"`
	Signature []byte
}

const (
	RecoveryAttempt = "attempt"
	RecoveryApprove = "approve"
)

// RecoveryReportBytes is what the reporter signs.
func RecoveryReportBytes(r RecoveryReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-recovery-report-1\x00"), raw...)
}

// Command is the report's Raft entry. features is what the entry names:
// account-recovery-cards-v1 (and credential revisions under it) while the
// stored catalog has them off; the first such entry turns them on.
func (r RecoveryReport) Command(features buildinfo.Features) (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, Key: CatalogKey, Expected: r.RootRevision, Value: string(raw), Features: features}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

// recoveryFeatures is what a recovery report on s must name: nothing, as
// recovery cards are the 0.1.0 baseline.
func (p Policy) recoveryFeatures(s state.State) (buildinfo.Features, error) {
	if _, err := p.Catalog(s); err != nil {
		return buildinfo.Features{}, err
	}
	return buildinfo.Features{}, nil
}

// recoveryCatalog is the catalog a recovery report applies to: s's, with
// credential revisions and recovery cards on (the 0.1.0 baseline).
func recoveryCatalog(c access.Catalog, _ buildinfo.Features) access.Catalog {
	return c.WithCredentialRevisions().WithRecoveryCards()
}

// recoveryReportCommand checks a report's own shape and signature and
// builds its entry. Everything it checks is fixed by the bytes and s.
func (p Policy) recoveryReportCommand(s state.State, caller [32]byte, raw []byte) (state.Command, RecoveryReport, error) {
	var r RecoveryReport
	if canonical(raw, &r) != nil || r.Schema != 1 || r.Reporter != caller || r.Cluster != p.Cluster || r.At <= 0 || r.At > 1<<62 ||
		!ed25519.Verify(r.Reporter[:], RecoveryReportBytes(r), r.Signature) {
		return state.Command{}, r, access.ErrDenied
	}
	switch r.Kind {
	case RecoveryAttempt:
		if r.Card == "" || r.CardRevision == 0 || r.Request != "" || r.Ok != (r.Next != nil) {
			return state.Command{}, r, access.ErrDenied
		}
	case RecoveryApprove:
		if r.Card != "" || r.CardRevision != 0 || r.Ok || r.Request == "" {
			return state.Command{}, r, access.ErrDenied
		}
	default:
		return state.Command{}, r, access.ErrDenied
	}
	// Only a voter holds the master key that seals and opens cards, and
	// only voters' root shells may approve.
	members, err := p.Members(s)
	if err != nil || !members.VoterKey(r.Reporter) {
		return state.Command{}, r, access.ErrDenied
	}
	features, err := p.recoveryFeatures(s)
	if err != nil {
		return state.Command{}, r, err
	}
	cmd, err := r.Command(features)
	return cmd, r, err
}

// ResolveRecoveryReport checks a report from caller and builds its entry.
// It does not check At against the clock; the node admitting it does.
func (p Policy) ResolveRecoveryReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	current, err := p.Current(s)
	if err != nil {
		return state.Command{}, err
	}
	cmd, r, err := current.recoveryReportCommand(s, caller, raw)
	if err != nil {
		return cmd, err
	}
	if _, found := s.LookupResult(cmd); found {
		return cmd, nil
	}
	_, _, err = current.applyRecoveryReport(s, r, cmd.Features)
	return cmd, err
}

// applyRecoveryReport is the one deterministic transition of a report.
func (p Policy) applyRecoveryReport(s state.State, r RecoveryReport, features buildinfo.Features) (access.Catalog, access.RecoveryApprovalOutcome, error) {
	c, err := p.Catalog(s)
	if err != nil {
		return c, 0, err
	}
	c = recoveryCatalog(c, features)
	if r.Next != nil && !p.recoveryCardSealed(s, r.User, *r.Next) {
		return c, 0, access.ErrConflict
	}
	if r.Kind == RecoveryAttempt {
		n, err := c.RecoveryAttempt(r.User, r.Card, r.CardRevision, r.Ok, r.Next)
		return n, 0, err
	}
	members, err := p.Members(s)
	if err != nil {
		return c, 0, err
	}
	voters := members.SessionIssuers()
	return c.RecoveryApprove(access.RecoveryApproval{User: r.User, Request: r.Request, At: r.At, Approver: r.Reporter, Next: r.Next}, voters)
}

// recoveryCardSealed: the new card's cells are in the builtin store,
// sealed for exactly this account and card by a voter.
func (p Policy) recoveryCardSealed(s state.State, user string, next access.Credential) bool {
	record, found, err := p.BuiltinCredential(s, credentials.BuiltinID(next.VerifierRef))
	return err == nil && found && !record.Consumed && record.Reference == next.VerifierRef && record.User == user && record.Credential == next.ID && record.Method == access.RecoveryCard
}

func (p Policy) reduceRecoveryReport(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	var r RecoveryReport
	if canonical([]byte(cmd.Value), &r) != nil || cmd.Kind != state.ModuleReport || r.Epoch != s.ModuleEpoch() {
		return nil, state.Forbidden
	}
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	want, _, err := current.recoveryReportCommand(s, r.Reporter, []byte(cmd.Value))
	if err != nil || want != cmd {
		return nil, state.Forbidden
	}
	c, _, err := current.applyRecoveryReport(s, r, cmd.Features)
	if err != nil {
		return nil, state.ConditionFailed
	}
	return current.checkpoint(s, c)
}

// isRecoveryReport tells a recovery report from the other catalog report
// (TenantRetirementReport) by its shape.
func isRecoveryReport(value string) bool {
	var r RecoveryReport
	return canonical([]byte(value), &r) == nil && slices.Contains([]string{RecoveryAttempt, RecoveryApprove}, r.Kind)
}
