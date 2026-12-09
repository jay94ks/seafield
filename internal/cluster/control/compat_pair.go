// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// CompatRefreshReport is a pair token's refresh rotation
// (access.RotateCompatRefresh), a node report on CatalogKey signed by the
// member node whose token endpoint took the refresh. It carries digests
// only: the client made the next refresh and keeps both secrets.
type CompatRefreshReport struct {
	Schema              uint8
	Kind                string // CompatRefreshKind
	Cluster             [32]byte
	Epoch, RootRevision uint64
	Reporter            [32]byte
	// At is the reporting node's time (unix seconds), checked against the
	// clock when admitted; the FSM reads no clock.
	At               int64
	User, Credential string
	Old, Next        string
	Signature        []byte
}

const (
	CompatRefreshKind = "rotate-compat-refresh"
	// CompatRefreshMethod is the node method that commits a report.
	CompatRefreshMethod = "compat-refresh-report"
)

// CompatRefreshReportBytes is what the reporter signs.
func CompatRefreshReportBytes(r CompatRefreshReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-compat-refresh-report-1\x00"), raw...)
}

// Command is the report's Raft entry.
func (r CompatRefreshReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, Key: CatalogKey, Expected: r.RootRevision, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

func isCompatRefreshReport(value string) bool {
	var r CompatRefreshReport
	return canonical([]byte(value), &r) == nil && r.Kind == CompatRefreshKind
}

// compatRefreshCommand checks a report's shape and signature (any current
// member may report) and builds its entry.
func (p Policy) compatRefreshCommand(s state.State, caller [32]byte, raw []byte) (state.Command, CompatRefreshReport, error) {
	var r CompatRefreshReport
	if canonical(raw, &r) != nil || r.Schema != 1 || r.Kind != CompatRefreshKind || r.Reporter != caller || r.Cluster != p.Cluster || r.At <= 0 || r.At > 1<<62 ||
		!access.ValidTokenDigest(r.Old) || !access.ValidTokenDigest(r.Next) || !ed25519.Verify(r.Reporter[:], CompatRefreshReportBytes(r), r.Signature) {
		return state.Command{}, r, access.ErrDenied
	}
	members, err := p.Members(s)
	if err != nil || !members.MemberKey(r.Reporter) {
		return state.Command{}, r, access.ErrDenied
	}
	cmd, err := r.Command()
	return cmd, r, err
}

// applyCompatRefresh is the one deterministic transition of a report.
func (p Policy) applyCompatRefresh(s state.State, r CompatRefreshReport) (access.Catalog, access.RefreshOutcome, error) {
	c, err := p.Catalog(s)
	if err != nil {
		return c, 0, err
	}
	return c.WithCompatPairs().RotateCompatRefresh(access.CompatRefresh{User: r.User, Credential: r.Credential, Old: r.Old, Next: r.Next, At: r.At})
}

// ResolveCompatRefreshReport checks a report from caller and builds its
// entry. Whether the rotation applies is the reducer's (a race with
// another rotation gets the typed CompatRefreshUnknown, not an error), and
// At against the clock is the admitting node's.
func (p Policy) ResolveCompatRefreshReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	current, err := p.Current(s)
	if err != nil {
		return state.Command{}, err
	}
	cmd, _, err := current.compatRefreshCommand(s, caller, raw)
	return cmd, err
}

func (p Policy) reduceCompatRefreshReport(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	var r CompatRefreshReport
	if canonical([]byte(cmd.Value), &r) != nil || cmd.Kind != state.ModuleReport || r.Epoch != s.ModuleEpoch() {
		return nil, state.Forbidden
	}
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	want, _, err := current.compatRefreshCommand(s, r.Reporter, []byte(cmd.Value))
	if err != nil || want != cmd {
		return nil, state.Forbidden
	}
	c, _, err := current.applyCompatRefresh(s, r)
	switch {
	case errors.Is(err, access.ErrCompatRefreshUnknown):
		return nil, state.CompatRefreshUnknown
	case errors.Is(err, access.ErrDenied):
		return nil, state.Forbidden
	case err != nil:
		return nil, state.ConditionFailed
	}
	return current.checkpoint(s, c)
}
