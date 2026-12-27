// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/binary"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/eventlog"
	"strings"
	"sync"
	"unicode/utf8"

	"encoding/json"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
)

const MembersKey = "control/members"

type NodeInvitation struct {
	Peer   config.Peer
	JoinID string
}
type NodeSelection struct{ ID string }

// NodeEndpointChange (set-node-endpoint) moves a joined server to a new
// endpoint (HOST:PORT) when its address or port changed. CAS: the entry's
// revision.
type NodeEndpointChange struct{ ID, Endpoint string }

// NodeCordonChange is cordon-node's payload. Reason is the operator's note
// (optional, at most 256 characters, one line). It lives only in the signed
// original and is projected on the node's scheduling view; uncordon-node
// keeps NodeSelection.
type NodeCordonChange struct {
	ID     string
	Reason string `json:",omitempty"`
}

func (c NodeCordonChange) Valid() bool {
	return lifecycle.ValidID(c.ID) && utf8.ValidString(c.Reason) && utf8.RuneCountInString(c.Reason) <= 256 && !strings.ContainsAny(c.Reason, "\x00\r\n")
}

// cordonTarget decodes a cordon-node (NodeCordonChange) or uncordon-node
// (NodeSelection) payload.
func cordonTarget(action string, payload []byte) (NodeCordonChange, error) {
	if action == "cordon-node" {
		var q NodeCordonChange
		if canonical(payload, &q) != nil || !q.Valid() {
			return NodeCordonChange{}, ErrCatalog
		}
		return q, nil
	}
	var q NodeSelection
	if canonical(payload, &q) != nil {
		return NodeCordonChange{}, ErrCatalog
	}
	return NodeCordonChange{ID: q.ID}, nil
}

// NodePauseChange is pause-node's payload. Hold keeps the pause until a new
// boot of the server or resume-node (NodeSelection).
type NodePauseChange struct {
	ID   string
	Hold bool `json:",omitempty"`
}

// pauseTarget decodes a pause-node (NodePauseChange) or resume-node
// (NodeSelection) payload.
func pauseTarget(action string, payload []byte) (NodePauseChange, error) {
	if action == "pause-node" {
		var q NodePauseChange
		if canonical(payload, &q) != nil || !lifecycle.ValidID(q.ID) {
			return NodePauseChange{}, ErrCatalog
		}
		return q, nil
	}
	var q NodeSelection
	if canonical(payload, &q) != nil || !lifecycle.ValidID(q.ID) {
		return NodePauseChange{}, ErrCatalog
	}
	return NodePauseChange{ID: q.ID}, nil
}

type NodeLifecycleChange struct {
	ID, Operation string
	Epoch         uint64
}
type NodeOperationWindow struct{ Epoch uint64 }

// CommandKey separates the CAS/receipt namespace without changing any existing
// signed operation's JSON shape or catalog root semantics.
func CommandKey(action string) string {
	if b, ok := actionBook(action); ok {
		return b.Key
	}
	if action == "rotate-ledger" {
		return StorageKey
	}
	return CatalogKey
}

func (p Policy) Members(s state.State) (membership.Directory, error) {
	key, err := identity.ParseKey(p.Genesis.Key)
	if err != nil || key != p.TrustRoot {
		return membership.Directory{}, ErrCatalog
	}
	raw, revision, err := readCheckpoint(s, MembersKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return membership.Directory{}, err
	}
	if raw == nil {
		return membership.New(p.Cluster, p.Genesis)
	}
	checked := p.membersKey(raw, revision)
	if d, ok := decodedMembers.get(checked); ok {
		// The same bytes, revision and policy as the last full decode: hand
		// out a copy, so callers still own what they change.
		return d, nil
	}
	if checkedMembers.has(checked) {
		// The same bytes passed every check below under this policy before;
		// only the decode is repeated, so callers still own their copy.
		if d, err := membership.DecodeChecked(raw); err == nil {
			decodedMembers.put(checked, d)
			return d, nil
		}
	}
	d, err := membership.Decode(raw)
	if err != nil || d.Revision != revision || d.Cluster != p.Cluster || d.Genesis != p.Genesis {
		return membership.Directory{}, ErrCatalog
	}
	if err := p.validateNodeOrigins(d); err != nil {
		return membership.Directory{}, err
	}
	checkedMembers.add(checked)
	decodedMembers.put(checked, d)
	return d, nil
}

// decodedMembers keeps the last checked directory Members decoded, under
// the same key as checkedMembers (the bytes, their revision and the
// policy). Every pass of every loop reads the directory, and decoding it
// again was the largest idle cost left. It holds one entry: the current
// view is what callers read. Get and put copy (Directory.Clone).
var decodedMembers = &membersMemo{}

type membersMemo struct {
	mu  sync.Mutex
	key [32]byte
	d   membership.Directory
	ok  bool
}

func (m *membersMemo) get(key [32]byte) (membership.Directory, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ok || m.key != key {
		return membership.Directory{}, false
	}
	return m.d.Clone(), true
}

func (m *membersMemo) put(key [32]byte, d membership.Directory) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.key, m.d, m.ok = key, d.Clone(), true
}

// membersKey names one members checkpoint under this policy: the bytes,
// their checkpoint revision and every policy field Members checks them by.
func (p Policy) membersKey(raw []byte, revision uint64) [32]byte {
	h := sha256.New()
	h.Write([]byte("sfc-members-checked-1\x00"))
	h.Write(p.Cluster[:])
	h.Write(p.TrustRoot[:])
	genesis, _ := json.Marshal(p.Genesis)
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(genesis))))
	h.Write(genesis)
	h.Write(binary.BigEndian.AppendUint64(nil, revision))
	h.Write(raw)
	return [32]byte(h.Sum(nil))
}

// checkedMembers remembers members checkpoints that already passed
// Members' full validation (decode, Validate, signed origins). Every
// reconcile pass, tunnel and member step reads the directory, and on lab
// the validation was most of sfcd's idle CPU. It is a pure memo: a key
// covers everything the result depends on, failures are never kept, and
// a few recent keys cover the views still being read.
var checkedMembers = &checkedSet{}

type checkedSet struct {
	mu   sync.Mutex
	keys [8][32]byte
	next int
}

func (c *checkedSet) has(key [32]byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range c.keys {
		if k == key {
			return true
		}
	}
	return false
}

func (c *checkedSet) add(key [32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range c.keys {
		if k == key {
			return
		}
	}
	c.keys[c.next] = key
	c.next = (c.next + 1) % len(c.keys)
}

// Current derives new session authority from active installed voters. Installed
// replication/provider membership and committed original grant verification
// are separate boundaries. Legacy static policies retain their pinned issuers.
func (p Policy) Current(s state.State) (Policy, error) {
	d, err := p.Members(s)
	if err != nil {
		return p, err
	}
	p.Issuers = d.SessionIssuers()
	return p, nil
}

// acceptedIssuer is only for records already retained by a committed operation.
// Historical membership is not permission to issue a new login/request, and a
// caller-supplied old timestamp cannot turn a new command into such a record.
func (p Policy) acceptedIssuer(s state.State, key [32]byte) bool {
	d, err := p.Members(s)
	return err == nil && d.HistoricalMemberKey(key)
}
func (p Policy) reduceMembers(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	p = current
	d, err := p.Members(s)
	if err != nil {
		return nil, state.Invalid
	}
	if strings.HasPrefix(cmd.Actor, "node/") {
		return p.reduceMemberReport(s, d, cmd)
	}
	if !strings.HasPrefix(cmd.Actor, "user/") {
		return nil, state.Forbidden
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(c, cmd, false)
	if err != nil || p.authorizeChange(s, c, op) != nil {
		return nil, state.Forbidden
	}
	switch op.Change.Action {
	case "rotate-node-identity":
		var q NodeIdentityChange
		if canonical(op.Change.Payload, &q) != nil {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		d, err = d.BeginIdentityRotation(q.ID, q.Operation, op.Change.Expected, s.Index()+1, origin)
	case "set-node-endpoint":
		var target NodeEndpointChange
		if canonical(op.Change.Payload, &target) != nil || !lifecycle.ValidID(target.ID) {
			return nil, state.Invalid
		}
		if entry, found := d.Entry(target.ID); found && entry.Revision != op.Change.Expected {
			return nil, state.ConditionFailed
		}
		origin, _ := json.Marshal(op)
		d, err = d.ChangeEndpoint(target.ID, op.Change.Expected, target.Endpoint, origin)
	case "drain-node":
		return p.beginNodeDrain(s, op, cmd)
	case "invite-node":
		var target NodeInvitation
		// The client picks the new server's id: a random nodeid, never one
		// given before (Invite checks); Name is how people refer to it. A
		// name-shaped id with no name (a test's fixed id) names itself.
		if op.Change.Expected != 0 || canonical(op.Change.Payload, &target) != nil || !lifecycle.ValidID(target.Peer.ID) || target.Peer.Name != "" && !config.ValidNodeName(string(target.Peer.Name)) {
			return nil, state.Invalid
		}
		r, rerr := p.Resources(s)
		if rerr != nil {
			return nil, state.Invalid
		}
		// A server that left keeps its id and records; its name is free at
		// once (devel/design/node-internal-id.md).
		d, err = d.Invite(target.Peer, target.JoinID, r.Networks.TunnelAddressesInUse())
	case "cancel-node-invite":
		var target NodeSelection
		if canonical(op.Change.Payload, &target) != nil || !lifecycle.ValidID(target.ID) {
			return nil, state.Invalid
		}
		d, err = d.CancelInvite(target.ID, op.Change.Expected)
	case "abort-node-join":
		var target NodeSelection
		if canonical(op.Change.Payload, &target) != nil || !lifecycle.ValidID(target.ID) {
			return nil, state.Invalid
		}
		// Before member-abort-join-v1 only a learner whose entry was the
		// directory's latest change could be given up; any other was
		// invalid (its stored origin failed validateNodeOrigins). An entry
		// without the feature keeps that verdict.
		if e, ok := d.Entry(target.ID); ok && e.Revision != d.Revision && !cmd.Uses(buildinfo.From(buildinfo.MemberAbortJoinV1)) {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		d, err = d.BeginAbortJoin(target.ID, op.Change.Expected, origin)
	case "cordon-node", "uncordon-node":
		target, targetErr := cordonTarget(op.Change.Action, op.Change.Payload)
		if targetErr != nil {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		d, err = d.SetCordon(target.ID, op.Change.Expected, op.Change.Action == "cordon-node", origin)
	case "pause-node", "resume-node":
		target, targetErr := pauseTarget(op.Change.Action, op.Change.Payload)
		// The leader adds the feature only when every member knows the mark.
		if targetErr != nil || !cmd.Uses(buildinfo.From(buildinfo.MemberNodePauseV1)) {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		d, err = d.SetPause(target.ID, op.Change.Expected, op.Change.Action == "pause-node", target.Hold, op.At, origin)
	case "promote-node", "demote-node":
		var target NodeSelection
		if canonical(op.Change.Payload, &target) != nil {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		if op.Change.Action == "demote-node" {
			plan, planErr := p.nodeVotingPlan(s, target.ID)
			if planErr != nil {
				return nil, state.Invalid
			}
			if plan.Expected != op.Change.Expected {
				return nil, state.ConditionFailed
			}
			if code := plan.Rejection(); code != state.Applied {
				return nil, code
			}
			d, err = d.ChangeVote(target.ID, op.Change.Expected, false, origin)
		} else if entry, found := d.Entry(target.ID); found && entry.Voting != nil {
			d, err = d.ChangeVote(target.ID, op.Change.Expected, true, origin)
		} else {
			d, err = d.Promote(target.ID, op.Change.Expected)
		}
	case "force-remove-node":
		var target NodeForceChange
		if canonical(op.Change.Payload, &target) != nil {
			return nil, state.Invalid
		}
		if code := p.CheckNodeForceProbe(s, target, op.Change.Expected, op.At); code != state.Applied {
			return nil, code
		}
		origin, _ := json.Marshal(op)
		d, err = d.BeginForceRemoval(target.ID, target.Operation, op.Change.Expected, target.Epoch, origin, target.Probe)
	case "isolate-node", "restore-node", "remove-node", "resume-node-operation":
		var target NodeLifecycleChange
		if canonical(op.Change.Payload, &target) != nil {
			return nil, state.Invalid
		}
		origin, _ := json.Marshal(op)
		if op.Change.Action == "resume-node-operation" {
			d, err = d.ResumeNode(target.ID, target.Operation, op.Change.Expected, target.Epoch, origin)
		} else {
			if op.Change.Action == "remove-node" {
				plan, planErr := p.nodeRemovalPlan(s, target.ID)
				if planErr != nil {
					return nil, state.Invalid
				}
				if plan.Expected != op.Change.Expected || plan.Epoch != target.Epoch {
					return nil, state.ConditionFailed
				}
				if code := plan.Rejection(); code != state.Applied {
					return nil, code
				}
			}
			action := map[string]lifecycle.Action{"isolate-node": lifecycle.Isolate, "restore-node": lifecycle.Restore, "remove-node": lifecycle.Remove}[op.Change.Action]
			d, err = d.BeginNode(target.ID, target.Operation, action, op.Change.Expected, target.Epoch, origin)
		}
	case "rotate-node-operations":
		var window NodeOperationWindow
		if canonical(op.Change.Payload, &window) != nil {
			return nil, state.Invalid
		}
		d, err = d.RotateNodeOperations(op.Change.Expected, window.Epoch)
	default:
		return nil, state.Invalid
	}
	if err != nil {
		return nil, state.ConditionFailed
	}
	return p.memberCheckpoint(s, d)
}
func (p Policy) memberCheckpoint(s state.State, d membership.Directory) (map[string][]byte, state.Code) {
	raw, err := d.Encode()
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, MembersKey, p.Cluster, p.TrustRoot, d.Revision, raw)
}

// membersBook is the MembersKey book (books.go).
var membersBook = Book{
	Key: MembersKey,
	Actions: []string{
		"rotate-node-identity", "set-node-endpoint", "drain-node", "cordon-node", "uncordon-node", "pause-node", "resume-node",
		"invite-node", "cancel-node-invite", "abort-node-join", "promote-node", "demote-node",
		"isolate-node", "restore-node", "remove-node", "force-remove-node", "resume-node-operation",
		"rotate-node-operations",
	},
	AdmitReport: Policy.admitMembersReport,
	Events:      membersEvents,
	Reduce:      byKind(map[state.CommandKind]reducer{state.Module: Policy.reduceMembers}),
}

// admitMembersReport admits a node report on MembersKey before it is proposed.
func (p Policy) admitMembersReport(s state.State, cmd state.Command) error {
	_, err := p.memberReport(s, cmd)
	return err
}

// membersEvents emits node-cordoned/uncordoned for a cordon change.
func membersEvents(p Policy, e EventInput, emit eventEmitter) error {
	if e.Origin == nil || e.Action != "cordon-node" && e.Action != "uncordon-node" {
		return nil
	}
	target, err := cordonTarget(e.Action, e.Origin.Change.Payload)
	if err != nil {
		return ErrCatalog
	}
	kind := "node-cordoned"
	if e.Action == "uncordon-node" {
		kind = "node-uncordoned"
	}
	emit(kind, "node", eventlog.Target{Node: target.ID}, e.Base)
	return nil
}
