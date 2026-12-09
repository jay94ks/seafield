// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/diagnet"
)

// Node inspect topics (devel/design/diagnostics.md C4). Each answers what
// one server sees right now; nothing is read from or written to Raft.
const (
	InspectStatus    = "status"    // build, features, clock, leader, Raft index, debug features
	InspectRefusals  = "refusals"  // the recent refusals ring (C2)
	InspectEvents    = "events"    // the event log rows of this server
	InspectJournal   = "journal"   // the resource journals, read only, without specs
	InspectNet       = "net"       // links, routes, rules, neighbors, sysctls (deep)
	InspectNft       = "nft"       // nftables tables, chains and rules (deep)
	InspectConntrack = "conntrack" // tracked connections and table stats (deep)
	InspectWaits     = "waits"     // wake subscriptions and event loop steps (event-wait.md W8)
	InspectContainer = "container" // one cluster app container's settings and state (Container names it)
	InspectProblems  = "problems"  // failing event loop steps (R18 problems table, diagnostics C3)
)

// DeepInspectTopics need node.yaml diagnostics.enabled on the server.
var DeepInspectTopics = []string{InspectNet, InspectNft, InspectConntrack}

// NodeInspectTopics are the topics a NodeInspectQuery may name.
var NodeInspectTopics = []string{InspectStatus, InspectRefusals, InspectEvents, InspectJournal, InspectNet, InspectNft, InspectConntrack, InspectWaits, InspectContainer, InspectProblems}

// NodeInspectMaxBytes bounds one topic result. The result travels raw
// (json.RawMessage) in one SFCP User reply frame of 128 KiB, so this leaves
// room for the envelope and the reply around it; a larger result
// continues with After.
const NodeInspectMaxBytes = 96 << 10

// NodeInspectQuery reads one topic of one server. It needs that server's
// diagnostics-read grant.
type NodeInspectQuery struct {
	Node, Topic string
	// After continues a paged topic from an earlier Next: a refusal
	// sequence number (refusals), or a row count (journal).
	After uint64 `json:",omitempty"`
	// Container names a container on that server: for topic net (its name
	// or ID), whose network namespace is read instead of the host's; for
	// topic container (required), the cluster app (web, or its container
	// name sfc-cluster-app-web).
	Container string `json:",omitempty"`
	// Table and Grep narrow topic nft: one table by name, and only rules
	// with an expression containing Grep (a mark such as 0x5fc0e9e5 also
	// matches in the byte order the kernel holds it).
	Table string `json:",omitempty"`
	Grep  string `json:",omitempty"`
	// Conntrack narrows topic conntrack.
	Conntrack *diagnet.ConntrackFilter `json:",omitempty"`
}

func (q NodeInspectQuery) Valid() bool {
	return lifecycle.ValidID(q.Node) && slices.Contains(NodeInspectTopics, q.Topic) && (q.Container == "" && q.Topic != InspectContainer || (q.Topic == InspectNet || q.Topic == InspectContainer) && q.Container != "" && containerRef(q.Container)) &&
		(q.Table == "" || q.Topic == InspectNft && containerRef(q.Table)) && (q.Grep == "" || q.Topic == InspectNft && grepText(q.Grep)) &&
		(q.Conntrack == nil || q.Topic == InspectConntrack && q.Conntrack.Valid())
}

// grepText is a short printable search string.
func grepText(s string) bool {
	if len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// containerRef is an engine container name or ID: what the engine itself
// accepts, at most 128 bytes.
func containerRef(s string) bool {
	if len(s) > 128 {
		return false
	}
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || i > 0 && (r == '_' || r == '.' || r == '-')) {
			return false
		}
	}
	return true
}

// NodeInspectRead is what the entry server sends to the inspected server:
// the checked diagnostics read and the query.
type NodeInspectRead struct {
	Read  NodeDiagnosticsRead
	Query NodeInspectQuery
}

func (r NodeInspectRead) Valid() bool {
	return r.Query.Valid() && r.Read.Node == r.Query.Node && r.Read.Purpose == NodeReadDiagnostics
}

// NodeInspectReply is the envelope one topic result travels in (C5). A
// server that relays it checks only the envelope and passes Data on
// without decoding it, so a newer server's result with more fields reaches
// the reader through an older relay. ResultSchema is the topic result's
// own schema; the reader decodes Data leniently.
type NodeInspectReply struct {
	Schema       uint8
	Node, Topic  string
	ResultSchema uint8
	Size         int
	Digest       [32]byte
	Data         json.RawMessage
	// Off says the topic needs node.yaml diagnostics.enabled, which is
	// off on that server; Data is then {}.
	Off bool `json:",omitempty"`
}

// NodeInspectReplyOf wraps one encoded topic result.
func NodeInspectReplyOf(q NodeInspectQuery, resultSchema uint8, data []byte) NodeInspectReply {
	return NodeInspectReply{Schema: 1, Node: q.Node, Topic: q.Topic, ResultSchema: resultSchema, Size: len(data), Digest: sha256.Sum256(data), Data: data}
}

// Valid checks the envelope against the query it answers.
func (r NodeInspectReply) Valid(q NodeInspectQuery) bool {
	return r.Schema == 1 && r.Node == q.Node && r.Topic == q.Topic && r.ResultSchema > 0 && r.Size == len(r.Data) && r.Size > 0 && r.Size <= NodeInspectMaxBytes && sha256.Sum256(r.Data) == r.Digest && json.Valid(r.Data)
}
