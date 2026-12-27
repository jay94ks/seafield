// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// AppFactsKey is the book of the observation-facts activation
// (devel/design/r14-observation-facts.md). The leader commits one report once
// every member has buildinfo.AppObservationFactsV1; the entry names the
// feature, so a build without it halts there, and the state's features-used
// record (state.FeaturesUsed) holds it from then on. AppPlanning reads that
// record: an execution begun after the activation takes fact-only
// observations.
const AppFactsKey = "control/app-facts"

// AppFactsReport is the leader's activation request.
type AppFactsReport struct {
	Schema  uint8
	Cluster [32]byte
	// Node is the member name; Key its current peer key, which signs.
	Node      string
	Key       [32]byte
	Epoch, At uint64
	Signature []byte
}

type appFactsRecord struct {
	Schema  uint8
	Cluster [32]byte
	// Index is the Raft command index of the activation.
	Index uint64
}

func AppFactsReportBytes(r AppFactsReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-app-facts-report-1\x00"), raw...)
}

func (r AppFactsReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Key[:]), Epoch: r.Epoch, Key: AppFactsKey, Value: string(raw)}
	cmd.Features, _ = buildinfo.NewFeatures(buildinfo.AppObservationFactsV1)
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

func (p Policy) appFactsReport(s state.State, cmd state.Command) (AppFactsReport, error) {
	var r AppFactsReport
	if cmd.Kind != state.ModuleReport || cmd.Key != AppFactsKey || !cmd.Uses(buildinfo.From(buildinfo.AppObservationFactsV1)) || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || !validID(r.Node) || r.At == 0 || !ed25519.Verify(r.Key[:], AppFactsReportBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	want, err := r.Command()
	if err != nil || cmd != want {
		return r, ErrCatalog
	}
	d, err := p.Members(s)
	if err != nil {
		return r, err
	}
	entry, ok := d.Entry(r.Node)
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || err != nil || key != r.Key || !d.MemberKey(r.Key) {
		return r, access.ErrDenied
	}
	return r, nil
}

func (p Policy) reduceAppFacts(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if _, err := p.appFactsReport(s, cmd); err != nil {
		return nil, state.Forbidden
	}
	if s.Object(AppFactsKey).Present {
		return state.Refuse("the observation-facts activation is already committed")
	}
	raw, err := json.Marshal(appFactsRecord{Schema: 1, Cluster: p.Cluster, Index: s.Index() + 1})
	if err != nil {
		return nil, state.Invalid
	}
	return map[string][]byte{AppFactsKey: raw}, state.Applied
}

// AppFactsActive reports whether the activation is committed in s.
func AppFactsActive(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppObservationFactsV1)
}

var appFactsBook = Book{
	Key:    AppFactsKey,
	Reduce: Policy.reduceAppFacts,
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.appFactsReport(s, cmd)
		return err
	},
	ReportOnly: true,
}

// gatewayConsumersUsed reports whether an applied entry of s used
// buildinfo.AppGatewayConsumerV1: from then on a granted ingress backend adds
// no network consumer demand. Entries before it keep the old verdict, on
// every node and on replay.
func gatewayConsumersUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppGatewayConsumerV1)
}

// ingressDefaultsUsed reports whether an applied entry of s used
// buildinfo.AppIngressDefaultsV1: from then on a server's default node limit
// (the one no administrator set) has 4096 ingress requests and 256MiB of
// ingress buffer, not 2048 and 128MiB. Entries before it keep the old default
// on every node and on replay; a stored limit is never changed.
func ingressDefaultsUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppIngressDefaultsV1)
}

// ingressDefaultsKeptUsed reports whether an applied entry of s used
// buildinfo.AppIngressDefaultsKeptV1: from then on the raised default node
// limit stays on quotas a change returns, on every node and on replay.
func ingressDefaultsKeptUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppIngressDefaultsKeptV1)
}

// followedAbsentUsed reports whether an applied entry of s used
// buildinfo.AppFollowedAbsentV1: from then on a followed singleton Task whose
// goal is gone adds no consumer demand and no refusal. Entries before it keep
// the old verdict, on every node and on replay.
func followedAbsentUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppFollowedAbsentV1)
}

// inputsCarryUsed reports whether an applied entry of s used
// buildinfo.AppInputsCarryV1: from then on an inputs stage updated in place
// is accepted while its Task's binding source still names the older
// revision, and bind-inputs may move that source. Entries before it keep the
// old verdict, on every node and on replay.
func inputsCarryUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppInputsCarryV1)
}
