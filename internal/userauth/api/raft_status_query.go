// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/observability"
)

type RaftNodeStatus struct {
	LastManualCompact                                             *RaftCompactNode `json:",omitempty"`
	Node, Role                                                    string
	Term                                                          uint64
	MatchIndex, AppliedIndex, SnapshotIndex, LogBytes, LogEntries *uint64 `json:",omitempty"`
	LastContact, ObservedAt                                       uint64
	Lag                                                           *uint64 `json:",omitempty"`
	Stale                                                         bool
	// Waiting: the server did not answer this query in time; its row may
	// be old or empty ("대기 중", node-observation-topics.md 6-1).
	Waiting bool `json:",omitempty"`
	// Version is the server's build version from its latest report (this
	// server's own for its row), "" when unknown (upgrades.md 3-5).
	Version string `json:",omitempty"`
	// Features are the feature names the server last reported (its own row:
	// this build's), empty for the major's baseline.
	Features []string `json:",omitempty"`
	// WebDaemon is the server's sfwd, for a server that runs one, from a
	// fresh report (buildinfo.MemberWebDaemonV1).
	WebDaemon *observability.WebDaemon `json:",omitempty"`
}

// WebWriter names the web's writer and its number.
type WebWriter struct {
	Node      string
	Term, Seq uint64
}

type RaftStatus struct {
	LastManualCompact                                   *control.CompactSummary `json:",omitempty"`
	ObservationStorageError                             string                  `json:",omitempty"`
	NodesNext                                           string
	NodesRootRevision                                   uint64
	Leader, ObservedBy                                  string
	Term, CommitIndex, AppliedIndex, ConfigurationIndex uint64
	Voters, Quorum, RespondingVoters                    int
	// WebWriter is the server whose sfwd writes the web data, as the
	// answering server's hold table has it (voters only).
	WebWriter                            *WebWriter `json:",omitempty"`
	ObservedAt, ContactMaxAge            uint64
	Stale, LocalLastAppliedAuthorization bool
	// QuorumHeld: the cluster has a working majority as far as this server
	// can tell. On the leader it is RespondingVoters >= Quorum. A follower
	// sees only itself and the leader directly (RespondingVoters <= 2), so
	// it holds while the leader's heartbeats arrive within ContactMaxAge
	// this term: a leader that loses its majority steps down within its
	// lease and stops sending them.
	QuorumHeld            bool
	Local                 observability.Consensus
	Nodes                 []RaftNodeStatus
	Elections             []cluster.ElectionObservation
	ElectionEventsDropped uint64
	Ledger                control.Storage
	// Writes counts the Raft entries this server appended as leader in the
	// current term, by kind (R14). Empty on a follower. WritesSince is when
	// the counts started, Unix milliseconds.
	Writes      []cluster.WriteCount `json:",omitempty"`
	WritesSince uint64               `json:",omitempty"`
}

// RaftStatusQuery selects a page of the node rows; After is the previous
// page's NodesNext.
type RaftStatusQuery struct {
	After string `json:",omitempty"`
}

func (q RaftStatusQuery) Valid() bool { return len(q.After) <= 512 }

// RaftStatusMethod answers from the server it reaches, without going to the
// leader: it reports that server's own view of consensus.
var RaftStatusMethod = Method[RaftStatusQuery, RaftStatus]{Name: "raft-status"}

// LeaderRaftStatusMethod is raft-status answered by the leader: a follower
// forwards it like any other leader method, so a client sees the leader's
// view (every voter's contact, Writes) through whichever node it trusts,
// without knowing where the leader is. It reads with quorum, so when the
// leader cannot answer the client asks raft-status instead.
var LeaderRaftStatusMethod = Method[RaftStatusQuery, RaftStatus]{Name: "leader-raft-status"}
