// SPDX-License-Identifier: Apache-2.0

// Package webd is the contract between sfcd and sfwd, the web daemon of the
// same server (devel/proposals/sfwd-split.md, sections 5 and 7.1). sfwd only
// asks and sfcd never pushes: one request and one answer per connection, on a
// socket sfcd opens for the sfwd user alone. The one ask, hold, waits on the
// sfcd side and is made again at once; being asked is sfwd's lease. The
// version only grows by adding fields; a peer of another version is refused
// with a reason that names both.
package webd

import "time"

// Version is the contract version both sides send.
const Version = 1

// OpHold is the long ask that keeps sfwd's lease.
const OpHold = "hold"

// OpWriter asks for the web's writer hold.
const OpWriter = "writer"

// What a writer ask does. Taking gives a new number; renewing never creates a
// hold.
const (
	WriterTake    = "take"
	WriterRenew   = "renew"
	WriterRelease = "release"
)

// WriterAskTimeout bounds sfcd's ask of the leader.
const WriterAskTimeout = 4 * time.Second

// MaxWait bounds one ask on the sfcd side.
const MaxWait = 30 * time.Second

// Lease is how long after its last ask sfwd still counts as there: twice the
// long wait, as for sfvd.
const Lease = 2 * MaxWait

// Request is what sfwd sends.
type Request struct {
	Version int    `json:"version"`
	Op      string `json:"op"`
	// After is the Seq of the last answer.
	After uint64 `json:"after,omitempty"`
	// SFWD is sfwd's own build version.
	SFWD string `json:"sfwd,omitempty"`
	// Do, Term and Seq are a writer ask's.
	Do   string `json:"do,omitempty"`
	Term uint64 `json:"term,omitempty"`
	Seq  uint64 `json:"seq,omitempty"`
}

// Response is what sfcd answers.
type Response struct {
	Error  string        `json:"error,omitempty"`
	Hold   *HoldAnswer   `json:"hold,omitempty"`
	Writer *WriterAnswer `json:"writer,omitempty"`
}

// WriterAnswer answers a writer ask.
type WriterAnswer struct {
	// Off: this cluster has no writer rule yet, so sfwd works as before.
	Off  bool   `json:"off,omitempty"`
	Term uint64 `json:"term,omitempty"`
	Seq  uint64 `json:"seq,omitempty"`
	// Node holds the writer instead.
	Node string `json:"node,omitempty"`
	// Reason says why there is no hold: held, not-holder, no-quorum,
	// not-ready or unavailable. Empty when there is one.
	Reason string `json:"reason,omitempty"`
}

// HoldAnswer answers a hold.
type HoldAnswer struct {
	Seq          uint64 `json:"seq"`
	LeaseSeconds int    `json:"leaseSeconds"`
}
