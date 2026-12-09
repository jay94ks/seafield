// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/diagnet"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// NodeInspectMethod reads one diagnostics topic of one server
// (devel/design/diagnostics.md C4). It needs that server's diagnostics-read
// grant. The reply is an envelope; Data decodes as the topic's type below.
var NodeInspectMethod = Method[control.NodeInspectQuery, control.NodeInspectReply]{Name: "node-inspect"}

// The topic results. Each has its own Schema and grows by adding fields;
// a reader keeps fields it does not know (devel/design/diagnostics.md C5).

// InspectStatus is topic status.
type InspectStatus struct {
	Schema  uint8
	Node    string
	Version string // build version (buildinfo.Version)
	// Features are this build's announced features (buildinfo.Own), by name.
	Features []string
	// Started and Now are this server's clock (RFC 3339), so a reader can
	// compare it with its own.
	Started, Now string
	NowMillis    int64
	// Leader is the Raft leader this server knows, "" when none.
	Leader   string `json:",omitempty"`
	IsLeader bool   `json:",omitempty"`
	// Index is the Raft index this read was answered at.
	Index uint64
	// Debug are the features node.yaml diagnostics.debug turned on.
	Debug []string
	// Network, Workload and Ingress say which parts run on this server.
	Network, Workload, Ingress bool
}

// InspectRefusals is topic refusals: the kept refusals after the query's
// After, oldest first.
type InspectRefusals struct {
	Schema  uint8
	Node    string
	Entries []RefusalEntry
	// Next is the cursor for the following page.
	Next uint64
	// Gap says refusals after After were dropped before they were read;
	// More says this page stopped at its byte limit.
	Gap  bool `json:",omitempty"`
	More bool `json:",omitempty"`
}

// RefusalEntry is one kept refusal.
type RefusalEntry struct {
	Seq     uint64
	At      string // RFC 3339
	Method  string
	Actor   string `json:",omitempty"` // account ID, when the request verified
	Code    string
	Refusal *Refusal `json:",omitempty"`
}

// InspectEvents is topic events: the latest event log rows about this
// server (the same rows as the diagnostics bundle), oldest first.
type InspectEvents struct {
	Schema uint8
	Node   string
	Events []InspectEvent
	// Omitted says what is left out: events-gap, events-older,
	// events-unavailable.
	Omitted []string `json:",omitempty"`
}

// InspectEvent is one event log row.
type InspectEvent struct {
	At                                                   uint64 // Unix milliseconds
	Kind, Scope, Node, Tenant, App, Service, Code, State string `json:",omitempty"`
}

// InspectWaits is topic waits (devel/design/event-wait.md W8): each wake
// subscription of this server and each event loop step, with why it last
// ran. Times are Unix milliseconds; zero means never.
type InspectWaits struct {
	Schema uint8
	Node   string
	Subs   []InspectWaitSub  `json:",omitempty"`
	Loops  []InspectWaitLoop `json:",omitempty"`
}

// InspectProblems is topic problems (devel/design/diagnostics.md C3): each
// event loop step of this server that is failing now. Loop and Step are the
// names topic waits shows. First is when this cause was first seen, Last
// the latest failed run; times are Unix milliseconds. Error is cut at 2KiB.
type InspectProblems struct {
	Schema   uint8
	Node     string
	Problems []InspectProblem `json:",omitempty"`
	// Omitted counts the entries left off the end to fit the reply.
	Omitted uint64 `json:",omitempty"`
}

// InspectProblem is one failing step.
type InspectProblem struct {
	Loop, Step  string
	Error       string
	First, Last uint64
	Count       uint64
}

// InspectWaitSub is one wake subscription.
type InspectWaitSub struct {
	Name    string
	On      []string
	Wakes   uint64
	LastAt  uint64 `json:",omitempty"`
	Pending bool   `json:",omitempty"`
}

// InspectWaitLoop is one event loop.
type InspectWaitLoop struct {
	Name  string
	Steps []InspectWaitStep `json:",omitempty"`
	// Missed are changes a safety pass made that no reason asked for (W7).
	Missed []InspectWaitMissed `json:",omitempty"`
}

// InspectWaitStep is one step of a loop.
type InspectWaitStep struct {
	Name     string
	LastRun  uint64   `json:",omitempty"`
	Why      []string `json:",omitempty"`
	Took     string   `json:",omitempty"`
	Runs     uint64
	Next     uint64 `json:",omitempty"`
	Error    string `json:",omitempty"`
	Failures int    `json:",omitempty"`
	// Skipped counts drift-only runs skipped because the outside state
	// provably did not move (EN1).
	Skipped uint64 `json:",omitempty"`
}

// InspectWaitMissed is one unasked change.
type InspectWaitMissed struct {
	Step string
	At   uint64
}

// InspectJournal is topic journal: every resource of the server's open
// reconcile journals, sorted by journal file and key, without specs. Rows
// start at the query's After (a row count); Next continues, and rows can
// shift when journals change between reads.
type InspectJournal struct {
	Schema uint8
	Node   string
	Rows   []JournalRow
	Next   uint64
	More   bool `json:",omitempty"`
}

// JournalRow is one journal resource (reconcile.JournalRow).
type JournalRow = reconcile.JournalRow

// InspectNet is topic net: the server's network namespaces read through
// netlink (diagnet). Today the host namespace; Truncated says rows were
// left out to fit the reply (see each namespace's Errors).
type InspectNet struct {
	Schema     uint8
	Node       string
	Namespaces []diagnet.Namespace
	Truncated  bool `json:",omitempty"`
}

// InspectContainer is topic container: one cluster app container as its
// node's engine holds it, in the app inspect projection (environment
// names only, no host paths). Error says why there is no Detail.
type InspectContainer struct {
	Schema uint8
	Node   string
	App    string
	Detail *containerops.ContainerDetail `json:",omitempty"`
	Error  string                        `json:",omitempty"`
}

// InspectNft is topic nft: the host namespace's nftables tables, chains
// and rules (diagnet.Nft). Legacy says iptables-legacy tables exist, which
// nftables cannot show. Truncated says rules were left out to fit.
type InspectNft struct {
	Schema    uint8
	Node      string
	Tables    []diagnet.NftTable
	Legacy    bool   `json:",omitempty"`
	Truncated bool   `json:",omitempty"`
	Error     string `json:",omitempty"`
}

// InspectConntrack is topic conntrack: the flows matching the query's
// filter from its After (a row count), how many matched, and the table's
// size and error counters.
type InspectConntrack struct {
	Schema  uint8
	Node    string
	Flows   []diagnet.Flow
	Matched int
	Next    uint64
	More    bool `json:",omitempty"`
	Stats   diagnet.ConntrackStats
	Error   string `json:",omitempty"`
}
