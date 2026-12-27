// SPDX-License-Identifier: Apache-2.0

// Package nodeengine is the read of one node's container engine for its
// screen and `sfcli node engine`: what it runs, how it is set, and what its
// containers are short of. It is answered on request; nothing is kept.
package nodeengine

// Request is one question over SFCP NodeEngine. Disk also asks for the size
// of the engine's data directory, which walks it.
type Request struct {
	Schema uint8
	Disk   bool `json:",omitempty"`
}

// Valid reports whether the request is well formed.
func (r Request) Valid() bool { return r.Schema == 1 }

// Reply answers a Request: the report, or Code when there is none.
type Reply struct {
	Schema uint8
	Report Report `json:",omitempty"`
	Code   string `json:",omitempty"`
}

// CodeFailed is an engine that did not answer.
const CodeFailed = "failed"

// MaxContainers bounds the container list of one report; Truncated says more
// exist.
const MaxContainers = 200

// DiskUse is the engine's own account of the bytes it stores.
type DiskUse struct{ Images, Containers, Volumes, BuildCache uint64 }

// Report is the engine of one node as read now.
type Report struct {
	Name, Version, API string `json:",omitempty"`
	// Boot is the engine's boot id in the event feed, Event the newest event
	// number sfcd received, Behind how many of those are not handled yet and
	// Gaps how often the engine reported dropped events since sfcd started.
	Boot   string `json:",omitempty"`
	Event  uint64
	Behind uint64
	Gaps   uint64
	// Settings are node.yaml's engine values with defaults filled in, Applied
	// those of the daemon.json the engine reads at start. RestartNeeded says
	// they differ.
	Settings Settings
	// FileDigest is node.yaml's SHA-256, which a save names; sent once every
	// node takes engine changes.
	FileDigest    string `json:",omitempty"`
	Applied       Settings
	RestartNeeded bool `json:",omitempty"`
	// FileUnread says node.yaml could not be read now: Settings are those
	// sfcd started with.
	FileUnread bool `json:",omitempty"`
	// RestartUnknown says why it cannot be told whether a restart is needed.
	RestartUnknown string `json:",omitempty"`
	Containers     []Container
	Truncated      bool `json:",omitempty"`
	// LogSince is the Unix second the engine started, from which log drops
	// are counted. LogsUnknown is an engine that does not report its log
	// queues, LogsFailed one that did not answer the question.
	LogSince    int64 `json:",omitempty"`
	LogsUnknown bool  `json:",omitempty"`
	LogsFailed  bool  `json:",omitempty"`
	Images      int
	Volumes     int
	Networks    int
	// DiskBytes is the size of the engine's data directory, set when asked.
	// Disk is what the engine says it stores, only when asked. DiskFailed
	// says it was asked and the engine did not answer in time.
	Disk       *DiskUse `json:",omitempty"`
	DiskFailed bool     `json:",omitempty"`
}

// Settings are the engine values an administrator sets.
type Settings struct {
	Build   bool
	Quiet   string
	Wait    string
	LogSize uint64 // bytes per container's log queue
}

// Container is one running container and its cgroup's counters. A pressure is
// the "some avg10" percentage; -1 when the kernel does not report it.
type Container struct {
	ID, Name    string
	OOMKills    uint64
	LastOOM     int64 `json:",omitempty"` // Unix seconds, seen since sfcd started
	CPU, Memory float64
	IO          float64
	// Log is the container's log queue, when the engine has one open.
	Log *LogQueue `json:",omitempty"`
}

// LogQueue is the engine's queue of one container's log lines: Bytes kept of
// Limit, the oldest and newest line numbers not yet taken, and the lines
// removed unread since the engine started. Busy says a write held the queue,
// so only Limit is known.
type LogQueue struct {
	Busy           bool `json:",omitempty"`
	Bytes, Limit   int64
	First, Last    uint64
	Acked, Dropped uint64
}

// Change is one request to change a node's engine: ActionSave writes
// node.yaml's engine values (from the file with Digest), ActionPlan says what
// a restart would end, ActionRestart restarts the engine and ActionStatus
// says how that went. The target node checks the user's own request.
type Change struct {
	Node   string
	Action string
	Digest string  `json:",omitempty"`
	Build  *bool   `json:",omitempty"`
	Quiet  *string `json:",omitempty"`
	Wait   *string `json:",omitempty"`
	Size   *string `json:",omitempty"`
	// Time is when the user asked for a restart, in Unix milliseconds. It is
	// signed with the request, so that the request restarts the engine once.
	Time int64 `json:",omitempty"`
}

// The actions of a Change.
const (
	ActionSave    = "save"
	ActionPlan    = "plan"
	ActionRestart = "restart"
	ActionStatus  = "status"
)

// Valid reports whether the change is well formed.
func (c Change) Valid() bool {
	values := c.Build != nil || c.Quiet != nil || c.Wait != nil || c.Size != nil
	switch c.Action {
	case ActionSave:
		return values && len(c.Digest) == 64 && c.Time == 0
	case ActionRestart:
		return !values && c.Digest == "" && c.Time > 0
	case ActionPlan, ActionStatus:
		return !values && c.Digest == "" && c.Time == 0
	}
	return false
}

// ChangeResult answers a Change. Code is empty when it was done, and Reason
// says more about a code.
type ChangeResult struct {
	Node, Action string
	Code         string `json:",omitempty"`
	Reason       string `json:",omitempty"`
	// Builds and Sessions are what a restart would end: image builds being
	// solved and exec sessions that run.
	Builds, Sessions int
	// Restarting says a restart asked earlier is still going on.
	Restarting bool `json:",omitempty"`
}

// The codes of a ChangeResult.
const (
	CodeFileChanged    = "file-changed"
	CodeFileLink       = "file-link"
	CodeFileUnwritable = "file-unwritable"
	CodeFileLayout     = "file-layout"
	CodeFileInvalid    = "file-invalid"
	CodeValue          = "value"
	CodeBusy           = "busy"
	CodeRestartFailed  = "restart-failed"
	// CodeClock is a restart whose time is too far from the node's clock,
	// CodeUsed one that is not newer than the last one the node took.
	CodeClock = "clock"
	CodeUsed  = "used"
)
