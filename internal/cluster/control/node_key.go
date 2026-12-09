// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Node keys (devel/design/node-key.md, Jay 2026-12-02 21:16–21:39 KST,
// tech lead 21:38/21:59 KST): one public key per joined node, put by that
// node's sfcd as the line of root's authorized_keys named NodeKeyName while
// the request is approved, unexpired and the node shell toggle is on for the
// node. A key opens what the shell opens, so the same toggle gates it.
//
// Raft keeps only the request and its decision (an indirect record); that a
// node put or removed the key is never recorded. Only putting needs an
// approval: removal (expiry, revoke, denial, the toggle going off) never does.

const (
	NodeKeyName = "seafield-node-key"
	// NodeKeyLife is the most a key lives from its request or its last
	// extension; once reached the node removes it.
	NodeKeyLife       = 7 * 24 * time.Hour
	maxNodeKeyPublic  = 8 << 10
	ApprovalNodeKey   = "node-key"
	nodeKeyPending    = "pending"
	nodeKeyApproved   = "approved"
	nodeKeyDenied     = "denied"
	nodeKeyRevoked    = "revoked"
	nodeKeyRequestAct = "request-node-key"
	nodeKeyApproveAct = "approve-node-key"
	nodeKeyDenyAct    = "deny-node-key"
	nodeKeyExtendAct  = "extend-node-key"
	nodeKeyRevokeAct  = "revoke-node-key"
)

var nodeKeyActions = []string{nodeKeyRequestAct, nodeKeyApproveAct, nodeKeyDenyAct, nodeKeyExtendAct, nodeKeyRevokeAct}

// NodeKeyRequest asks for PublicKey on Node.
type NodeKeyRequest struct {
	Node, PublicKey string
}

// NodeKeySelection names one request.
type NodeKeySelection struct {
	Node, ID string
}

// NodeKeyRecord is a node's one request. State is what was decided;
// whether it is in force at a time is Active.
type NodeKeyRecord struct {
	ID, Node              string
	PublicKey             string // "type base64", no options or comment
	Fingerprint           string // SHA256:… of PublicKey
	User, Username        string
	At, Until             int64 // Unix seconds
	State                 string
	Decision              *ApprovalDecision `json:",omitempty"`
	Origin                UserOperation
	Decided, Extended, By *UserOperation `json:",omitempty"`
	// An extension is asked for by the requester (Extend, ExtendState
	// pending) and decided like the request itself by a system
	// administrator (Extended, ExtendDecision). Until moves only when it is
	// approved, to at most NodeKeyLife from the decision.
	Extend         *UserOperation    `json:",omitempty"`
	ExtendState    string            `json:",omitempty"`
	ExtendDecision *ApprovalDecision `json:",omitempty"`
}

// NormalizeNodeKey parses an authorized_keys public key (no options) and
// returns it as "type base64" with its fingerprint. validNodeKeys reads
// stored records with it too, so if the accepted key types ever narrow, do
// it in the command checks (NodeKeyRequest.Valid), never here.
func NormalizeNodeKey(text string) (string, string, bool) {
	if text == "" || len(text) > maxNodeKeyPublic || strings.ContainsFunc(text, func(r rune) bool { return r != ' ' && unicode.IsControl(r) }) {
		return "", "", false
	}
	key, _, options, _, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil || len(options) != 0 {
		return "", "", false
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key), true
}

func (q NodeKeyRequest) Valid() bool {
	_, _, ok := NormalizeNodeKey(q.PublicKey)
	return lifecycle.ValidID(q.Node) && ok
}

func (q NodeKeySelection) Valid() bool {
	return lifecycle.ValidID(q.Node) && q.ID != "" && len(q.ID) <= 256
}

// Expired says the request's life has ended at at.
func (r NodeKeyRecord) Expired(at int64) bool { return at >= r.Until }

// Active says the node must hold the key at at: approved, unexpired and the
// shell toggle on for the node.
func (r NodeKeyRecord) Active(policy access.NodeShellPolicy, at int64) bool {
	_, enabled := policy.Node(r.Node)
	return r.State == nodeKeyApproved && !r.Expired(at) && enabled
}

// ApprovalState is the request's state word (approvals.md §3).
func (r NodeKeyRecord) ApprovalState(at int64) string {
	switch {
	case r.State == nodeKeyDenied:
		return ApprovalDenied
	case r.State == nodeKeyRevoked:
		return ApprovalRevoked
	case r.Expired(at):
		return ApprovalExpired
	case r.State == nodeKeyApproved && r.ExtendState == nodeKeyPending:
		return ApprovalPending
	case r.State == nodeKeyApproved:
		return ApprovalApproved
	}
	return ApprovalPending
}

// Line is the authorized_keys line the node writes.
func (r NodeKeyRecord) Line() string { return r.PublicKey + " " + NodeKeyName }

// NodeKey returns node's request, if any.
func (b NodeShellBook) NodeKey(node string) (NodeKeyRecord, bool) {
	for _, r := range b.NodeKeys {
		if r.Node == node {
			return cloneNodeShell(r), true
		}
	}
	return NodeKeyRecord{}, false
}

func nodeKeyAction(action string) bool { return slices.Contains(nodeKeyActions, action) }

// validNodeKeys checks the stored requests. It stays wide (each signed
// origin, its action and the record's own fields); the narrow checks are
// on the commands only, so replaying old commands never changes.
func validNodeKeys(cluster [32]byte, keys []NodeKeyRecord) bool {
	if len(keys) > maxNodeShellRecords {
		return false
	}
	previous := ""
	for _, r := range keys {
		var q NodeKeyRequest
		public, print, ok := NormalizeNodeKey(r.PublicKey)
		if r.Node <= previous || !ok || public != r.PublicKey || print != r.Fingerprint || r.Origin.VerifyOriginal(cluster) != nil || r.Origin.Change.Action != nodeKeyRequestAct ||
			canonical(r.Origin.Change.Payload, &q) != nil || q.Node != r.Node || r.ID != r.Origin.RequestID || r.At != r.Origin.At || r.User != r.Origin.Session.User || r.Until <= r.At {
			return false
		}
		for _, op := range []*UserOperation{r.Decided, r.Extended, r.By, r.Extend} {
			if op != nil && (op.VerifyOriginal(cluster) != nil || !nodeKeyAction(op.Change.Action)) {
				return false
			}
		}
		switch r.State {
		case nodeKeyPending:
		case nodeKeyApproved, nodeKeyDenied:
			if r.Decided == nil || r.Decision == nil {
				return false
			}
		case nodeKeyRevoked:
			if r.By == nil {
				return false
			}
		default:
			return false
		}
		switch r.ExtendState {
		case "":
		case nodeKeyPending:
			if r.Extend == nil {
				return false
			}
		case nodeKeyApproved, nodeKeyDenied:
			if r.Extend == nil || r.Extended == nil || r.ExtendDecision == nil {
				return false
			}
		default:
			return false
		}
		previous = r.Node
	}
	return true
}

// authorizeNodeKey is the admission check of a node key operation.
func (p Policy) authorizeNodeKey(c access.Catalog, b NodeShellBook, op UserOperation) error {
	admin := c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "") == nil
	switch op.Change.Action {
	case nodeKeyRequestAct:
		var q NodeKeyRequest
		if canonical(op.Change.Payload, &q) != nil || !q.Valid() {
			return access.ErrDenied
		}
		return c.AuthorizeNodeShell(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Node, b.Policy)
	case nodeKeyExtendAct:
		var q NodeKeySelection
		if canonical(op.Change.Payload, &q) != nil || !q.Valid() {
			return access.ErrDenied
		}
		return c.AuthorizeNodeShell(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Node, b.Policy)
	case nodeKeyRevokeAct:
		var q NodeKeySelection
		if canonical(op.Change.Payload, &q) != nil || !q.Valid() {
			return access.ErrDenied
		}
		if admin {
			return nil
		}
		r, ok := b.NodeKey(q.Node)
		if !ok || r.ID != q.ID || r.User != op.Session.User || c.VerifySession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At) != nil {
			return access.ErrDenied
		}
		return nil
	}
	if !admin {
		return access.ErrDenied
	}
	return nil
}

// reduceNodeKey applies a node key operation to b.
func (p Policy) reduceNodeKey(s state.State, c access.Catalog, b NodeShellBook, op UserOperation) (NodeShellBook, state.Code) {
	if p.authorizeNodeKey(c, b, op) != nil {
		return b, state.Forbidden
	}
	at := op.At
	if op.Change.Action == nodeKeyRequestAct {
		var q NodeKeyRequest
		_ = canonical(op.Change.Payload, &q)
		if op.Change.Expected != 0 {
			return b, state.Invalid
		}
		if _, err := p.nodeOwner(s, q.Node); err != nil {
			return b, state.Forbidden
		}
		public, print, _ := NormalizeNodeKey(q.PublicKey)
		user, _ := c.User(op.Session.User)
		r := NodeKeyRecord{ID: op.RequestID, Node: q.Node, PublicKey: public, Fingerprint: print, User: user.ID, Username: user.Username,
			At: at, Until: at + int64(NodeKeyLife/time.Second), State: nodeKeyPending, Origin: cloneNodeShell(op)}
		i := slices.IndexFunc(b.NodeKeys, func(r NodeKeyRecord) bool { return r.Node == q.Node })
		if i >= 0 {
			old := b.NodeKeys[i]
			// One request per node: a live one must be revoked first.
			if (old.State == nodeKeyPending || old.State == nodeKeyApproved) && !old.Expired(at) {
				return b, state.ConditionFailed
			}
			b.NodeKeys[i] = r
		} else {
			if len(b.NodeKeys) >= maxNodeShellRecords {
				return b, state.ConditionFailed
			}
			b.NodeKeys = append(b.NodeKeys, r)
			slices.SortFunc(b.NodeKeys, func(a, b NodeKeyRecord) int { return strings.Compare(a.Node, b.Node) })
		}
		return b, state.Applied
	}
	var q NodeKeySelection
	if canonical(op.Change.Payload, &q) != nil || !q.Valid() {
		return b, state.Invalid
	}
	i := slices.IndexFunc(b.NodeKeys, func(r NodeKeyRecord) bool { return r.Node == q.Node && r.ID == q.ID })
	if i < 0 {
		return b, state.ConditionFailed
	}
	r := &b.NodeKeys[i]
	actor, _ := c.User(op.Session.User)
	copy := cloneNodeShell(op)
	switch op.Change.Action {
	case nodeKeyApproveAct, nodeKeyDenyAct:
		// The decision answers the item the decider saw.
		if op.Change.Expected != b.Revision {
			return b, state.ConditionFailed
		}
		extension := r.State == nodeKeyApproved && r.ExtendState == nodeKeyPending
		if r.State != nodeKeyPending && !extension || r.Expired(at) {
			return b, state.ConditionFailed
		}
		approve := op.Change.Action == nodeKeyApproveAct
		if approve {
			if _, enabled := b.Policy.Node(r.Node); !enabled {
				return b, state.NodeShellDisabled
			}
		}
		decision := &ApprovalDecision{By: actor.Username, At: at}
		switch {
		case extension && approve:
			r.ExtendState, r.Until = nodeKeyApproved, at+int64(NodeKeyLife/time.Second)
			r.ExtendDecision, r.Extended = decision, &copy
		case extension:
			// The key stays until its Until.
			r.ExtendState, r.ExtendDecision, r.Extended = nodeKeyDenied, decision, &copy
		case approve:
			// At most NodeKeyLife from the decision.
			r.State, r.Until = nodeKeyApproved, at+int64(NodeKeyLife/time.Second)
			r.Decision, r.Decided = decision, &copy
		default:
			r.State, r.Decision, r.Decided = nodeKeyDenied, decision, &copy
		}
	case nodeKeyExtendAct:
		// The requester asks; a system administrator decides (approve or
		// deny above). Until does not move here.
		if op.Change.Expected != 0 {
			return b, state.Invalid
		}
		if r.User != op.Session.User || r.State != nodeKeyApproved || r.Expired(at) || r.ExtendState == nodeKeyPending {
			return b, state.ConditionFailed
		}
		r.Extend, r.ExtendState, r.ExtendDecision, r.Extended = &copy, nodeKeyPending, nil, nil
	case nodeKeyRevokeAct:
		if op.Change.Expected != 0 {
			return b, state.Invalid
		}
		if r.State != nodeKeyPending && r.State != nodeKeyApproved {
			return b, state.ConditionFailed
		}
		r.State, r.By = nodeKeyRevoked, &copy
	default:
		return b, state.Invalid
	}
	return b, state.Applied
}

// NodeKeyOwner is node's request as its own installed identity reads it,
// with the toggle it must check.
func (p Policy) NodeKeyOwner(s state.State, caller [32]byte, node string) (NodeKeyRecord, access.NodeShellPolicy, bool, error) {
	b, err := p.NodeShellOwner(s, caller, node)
	if err != nil {
		return NodeKeyRecord{}, access.NodeShellPolicy{}, false, err
	}
	r, ok := b.NodeKey(node)
	return r, b.Policy, ok, nil
}

// nodeKeyApprovals are the node key requests a system administrator sees.
func (p Policy) nodeKeyApprovals(s state.State, c access.Catalog, r ApprovalReader, f ApprovalFilter) ([]Approval, error) {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ApprovalNodeKey) || !p.allowed(c, r, "", access.ManageCluster, "") {
		return nil, nil
	}
	b, err := p.NodeShells(s)
	if err != nil {
		return nil, err
	}
	var out []Approval
	for _, row := range b.NodeKeys {
		a := Approval{Kind: ApprovalNodeKey, ID: row.Node + "/" + row.ID, Scope: ApprovalScope{Level: "cluster"},
			Subject:     "node key " + row.Fingerprint + " on " + row.Node,
			Effect:      "Lets the holder of this key log in to " + row.Node + " as root over SSH until it expires (at most 7 days per extension).",
			RequestedBy: row.Username, RequestedAt: row.At * 1000, ExpiresAt: row.Until * 1000, State: row.ApprovalState(r.At), Decision: row.Decision,
			Deciders: ApprovalDeciders{Role: "system-admin"}, Proof: "none", Revision: b.Revision}
		if row.State == nodeKeyApproved && row.ExtendState == nodeKeyPending && row.Extend != nil {
			// An extension asked for by the requester; the key stays until
			// ExpiresAt meanwhile.
			a.Subject = "extend " + a.Subject
			a.RequestedAt = row.Extend.At * 1000
		}
		a.CanDecide = a.State == ApprovalPending
		if !f.keeps(a) {
			continue
		}
		if a.CanDecide {
			q := NodeKeySelection{Node: row.Node, ID: row.ID}
			a.Approve, a.Deny = approvalCommand(nodeKeyApproveAct, q), approvalCommand(nodeKeyDenyAct, q)
		}
		out = append(out, a)
	}
	return out, nil
}

// NodeKeyStatus is what a node holds now, as it answers NodeKey (SFCP
// purpose 27).
type NodeKeyStatus struct {
	Node        string
	Placed      bool
	ID          string `json:",omitempty"`
	Fingerprint string `json:",omitempty"`
	Until       int64  `json:",omitempty"`
	Error       string `json:",omitempty"`
}

// NodeKeyStatusRead says whether session may ask node what key it holds (a
// system administrator, or a user who may open node's shell) and returns
// the node's current owner key to ask.
func (p Policy) NodeKeyStatusRead(s state.State, session access.Session, at int64, node string) ([32]byte, error) {
	p, err := p.Current(s)
	if err != nil {
		return [32]byte{}, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return [32]byte{}, err
	}
	b, err := p.NodeShells(s)
	if err != nil {
		return [32]byte{}, err
	}
	issuer := p.Issuer(session.Issuer)
	if c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") != nil && c.AuthorizeNodeShell(session, p.Cluster, issuer, at, node, b.Policy) != nil {
		return [32]byte{}, access.ErrDenied
	}
	return p.nodeOwner(s, node)
}
