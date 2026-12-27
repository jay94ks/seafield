// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// StandbyKey is the book that says whether this cluster still waits beside
// another one. Whether nothing of a cluster runs yet is a fixed fact that every
// member judges alike, so it is a record and not a node file: a whole
// replacement of an adopted item (a network's members, pools or gateway mode,
// a hosted registry that never started) is allowed only while it says
// StandbyWaiting, because then no node has made an interface, a container or a
// listener for it.
//
// The record is written StandbyWaiting once, by the initialization of a
// cluster whose first node has standby on, and never again; no record means a
// cluster that never waited. A node that starts without standby in a waiting
// cluster proposes StandbySwitched and holds off everything a standby holds
// off until it reads that record from its own applied state. StandbySwitched
// is final: there is no way back.
const StandbyKey = "control/standby"

// The phases of a cluster that waits. Phase "" is a cluster that never waited.
const (
	StandbyWaiting  = "waiting"
	StandbySwitched = "switched"
)

// StandbyReport is a member's signed proposal: Phase is StandbyWaiting from
// the initializing node, StandbySwitched from a node that leaves standby.
type StandbyReport struct {
	Schema       uint8
	Cluster      [32]byte
	Node         string
	Key          [32]byte
	Phase        string
	RootRevision uint64
	Epoch, At    uint64
	Signature    []byte
}

// StandbyNoteImportAction records that the bundle with this id and snapshot
// index is being imported while the cluster waits (StandbyImportNote). The
// importer sends it before the first adoption of a run, so that after the
// switch the cluster can tell the last export from the first one.
const StandbyNoteImportAction = "standby-note-import"

// StandbyImportNote is the payload of StandbyNoteImportAction.
type StandbyImportNote struct {
	BundleID      string
	SnapshotIndex uint64
}

// StandbyRecord is the root of the book. First and Last are the ids of the
// first and the last bundle noted while the cluster waited, and LastIndex is
// the snapshot index of the last one; all three are empty for a cluster that
// has no import noted, so its bytes do not change.
type StandbyRecord struct {
	Schema    uint8
	Cluster   [32]byte
	Phase     string
	First     string `json:",omitempty"`
	Last      string `json:",omitempty"`
	LastIndex uint64 `json:",omitempty"`
}

// StandbyImports is what the record says about the bundles imported while the
// cluster waited.
type StandbyImports struct {
	First, Last string
	LastIndex   uint64
}

// StandbyImportsOf is the bundles noted in s (all empty when none is).
func (p Policy) StandbyImportsOf(s state.State) (StandbyImports, error) {
	rec, err := p.standbyRecord(s)
	return StandbyImports{First: rec.First, Last: rec.Last, LastIndex: rec.LastIndex}, err
}

// StandbyReportBytes is what Signature signs.
func StandbyReportBytes(r StandbyReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-standby-report-1\x00"), raw...)
}

// Command is the signed node report that carries r.
func (r StandbyReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Key[:]), Epoch: r.Epoch, Key: StandbyKey, Expected: r.RootRevision, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

// StandbyRevision is the revision of the record, the Expected of a report.
func StandbyRevision(s state.State) uint64 { return s.Object(StandbyKey).Revision }

// StandbyPhase is the phase s holds: StandbyWaiting, StandbySwitched, or ""
// for a cluster that never waited. A record that cannot be read is an error:
// no node may then judge by it.
func (p Policy) StandbyPhase(s state.State) (string, error) {
	rec, err := p.standbyRecord(s)
	return rec.Phase, err
}

// standbyRecord is the record s holds, the zero one when there is none.
func (p Policy) standbyRecord(s state.State) (StandbyRecord, error) {
	o := s.Object(StandbyKey)
	if !o.Present {
		return StandbyRecord{}, nil
	}
	var rec StandbyRecord
	if canonical([]byte(o.Value), &rec) != nil || rec.Schema != 1 || rec.Cluster != p.Cluster || rec.Phase != StandbyWaiting && rec.Phase != StandbySwitched {
		return StandbyRecord{}, ErrCatalog
	}
	return rec, nil
}

func (p Policy) standbyReport(s state.State, cmd state.Command) (StandbyReport, error) {
	var r StandbyReport
	if cmd.Kind != state.ModuleReport || cmd.Key != StandbyKey || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || !validID(r.Node) || r.At == 0 || r.Phase != StandbyWaiting && r.Phase != StandbySwitched || !ed25519.Verify(r.Key[:], StandbyReportBytes(r), r.Signature) {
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

// ResolveStandbyReport is the command a member's forwarded report becomes, if
// the caller is the member it names.
func (p Policy) ResolveStandbyReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r StandbyReport
	if canonical(raw, &r) != nil || r.Key != caller {
		return state.Command{}, access.ErrDenied
	}
	cmd, err := r.Command()
	if err != nil {
		return cmd, err
	}
	_, err = p.standbyReport(s, cmd)
	return cmd, err
}

func (p Policy) reduceStandby(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.standbyReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	rec, err := p.standbyRecord(s)
	if err != nil {
		return nil, state.Invalid
	}
	have := rec.Phase
	switch {
	case have == r.Phase:
		return state.Refuse("the cluster is already " + have + ": nothing to record")
	case r.Phase == StandbyWaiting && have != "":
		return state.Refuse("a cluster is written waiting only by its initialization, and this one is " + have)
	case r.Phase == StandbyWaiting && !p.alone(s, r.Node):
		return state.Refuse("a cluster is written waiting only while its first node is its only member")
	case r.Phase == StandbySwitched && have != StandbyWaiting:
		return state.Refuse("a cluster that never waited has nothing to switch out of")
	}
	// The bundles noted while the cluster waited stay in the record at the
	// switch: after it they tell the last export from the first one.
	rec.Schema, rec.Cluster, rec.Phase = 1, p.Cluster, r.Phase
	raw, err := json.Marshal(rec)
	if err != nil {
		return nil, state.Invalid
	}
	return map[string][]byte{StandbyKey: raw}, state.Applied
}

// reduceStandbyNote is the standby-note-import reduction. It is accepted only
// while the cluster waits. The same bundle again changes nothing (a typed
// refusal the importer takes as done), and a bundle whose snapshot index is
// below the last one noted is refused by name: an older export must never
// follow a newer one.
func (p Policy) reduceStandbyNote(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeStandbyNote(users, op) != nil {
		return nil, state.Forbidden
	}
	var n StandbyImportNote
	if canonical(op.Change.Payload, &n) != nil || n.BundleID == "" || len(n.BundleID) > 128 || strings.ContainsAny(n.BundleID, "\r\n") {
		return nil, state.Invalid
	}
	rec, err := p.standbyRecord(s)
	if err != nil {
		return nil, state.Invalid
	}
	switch {
	case rec.Phase != StandbyWaiting:
		return state.Refuse("standby note: bundles are noted only while the cluster waits, and this one is " + phaseName(rec.Phase))
	case rec.Last == n.BundleID:
		return state.RefuseCode(AdoptAlready, "standby note: the bundle "+n.BundleID+" is the one noted last")
	case rec.Last != "" && n.SnapshotIndex < rec.LastIndex:
		return state.Refuse(fmt.Sprintf("standby note: the bundle %s (snapshot index %d) is older than the bundle imported last (%s, snapshot index %d)", n.BundleID, n.SnapshotIndex, rec.Last, rec.LastIndex))
	}
	if rec.First == "" {
		rec.First = n.BundleID
	}
	rec.Last, rec.LastIndex = n.BundleID, n.SnapshotIndex
	raw, err := json.Marshal(rec)
	if err != nil {
		return nil, state.Invalid
	}
	return map[string][]byte{StandbyKey: raw}, state.Applied
}

func phaseName(phase string) string {
	if phase == "" {
		return "a cluster that never waited"
	}
	return phase
}

// authorizeStandbyNote is the right of an adoption of the cluster's own
// settings: the action scope of the account, which only an administrator has.
func (p Policy) authorizeStandbyNote(c access.Catalog, op UserOperation) error {
	return c.OperationAllowed(op.Session, op.Change.Action)
}

// reduceStandbyCommand is the book's reduction: a signed user operation is a
// note of an import, anything else is a node's report (and is refused as it
// always was when it is not one).
func (p Policy) reduceStandbyCommand(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind == state.Module && strings.HasPrefix(cmd.Actor, "user/") {
		return p.reduceStandbyNote(s, cmd)
	}
	return p.reduceStandby(s, cmd)
}

var standbyBook = Book{
	Key:       StandbyKey,
	Actions:   []string{StandbyNoteImportAction},
	Reduce:    Policy.reduceStandbyCommand,
	Authorize: catalogScope(Policy.authorizeStandbyNote),
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.standbyReport(s, cmd)
		return err
	},
	ReportOnly: true,
}

// alone says node is the only member the cluster has ever had: the
// initialization of a cluster, before any other node was admitted.
func (p Policy) alone(s state.State, node string) bool {
	d, err := p.Members(s)
	if err != nil || len(d.Entries) != 1 {
		return false
	}
	_, ok := d.Entry(node)
	return ok
}
