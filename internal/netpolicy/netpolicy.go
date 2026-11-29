// SPDX-License-Identifier: Apache-2.0

// Package netpolicy is the shared shape of the per-level network lists:
// upstream DNS (devel/design/upstream-dns-levels.md) and app egress
// (devel/proposals/app-egress.md), joined by the common contract in
// devel/proposals/netpolicy-common.md.
//
// Both features keep one list of allowed entries and one of denied entries
// at each level (cluster → tenant → network → app), and both follow the
// same rules:
//
//   - a deny at any level wins over every level;
//   - private ranges are allowed only at the cluster level, and reserved
//     ranges nowhere;
//   - edits are a revision plus a delta, never a whole list;
//   - the effective list records which level every entry came from.
//
// They differ only in how the allowed lists join (Ordered for DNS, where a
// lower level adds after what it inherits; Union for egress) and in which
// entry kinds each level accepts (Grammar).
//
// Nothing here reads cluster state: control, the app.yaml parser, sfcli and
// the web daemon all call it. It must not import control, userauth or
// network (R18).
package netpolicy

// Level is where a list is set.
type Level uint8

const (
	Cluster Level = iota + 1
	Tenant
	// Network is a tenant network that chose its own DNS list
	// (Jay 2026-11-28 23:29 KST); egress has no network level.
	Network
	App
)

func (l Level) String() string {
	switch l {
	case Cluster:
		return "cluster"
	case Tenant:
		return "tenant"
	case Network:
		return "network"
	case App:
		return "app"
	}
	return "unknown"
}

// Origin is the level an entry or a deny came from, with the names that
// level needs ("" where they do not apply).
type Origin struct {
	Level   Level  `json:"level"`
	Tenant  string `json:"tenant,omitempty"`
	Network string `json:"network,omitempty"`
	App     string `json:"app,omitempty"`
}

// Scope names the levels an effective list is computed for: empty fields
// are levels that do not apply (the cluster always does).
type Scope struct {
	Tenant  string `json:"tenant,omitempty"`
	Network string `json:"network,omitempty"`
	App     string `json:"app,omitempty"`
}

// Refusal codes shared by both features (contract section 6). app.yaml
// reports them as INVALID_FIELD with the code in the detail.
const (
	CodeInvalid  = "INVALID_ENTRY"
	CodeDenied   = "ENTRY_DENIED"
	CodePrivate  = "PRIVATE_ENTRY"
	CodeReserved = "RESERVED_ENTRY"
	CodeLimit    = "ENTRY_LIMIT"
)

// Error is a refused entry or delta.
type Error struct {
	Code   string
	Entry  string // the value as written; "" for a whole-list refusal
	Reason string // short English reason for logs and details
	// DeniedBy is the deny that refused an add (CodeDenied only).
	DeniedBy *Origin
}

func (e *Error) Error() string {
	s := e.Code
	if e.Entry != "" {
		s += " " + e.Entry
	}
	if e.Reason != "" {
		s += ": " + e.Reason
	}
	return s
}

func fail(code, entry, reason string) *Error { return &Error{Code: code, Entry: entry, Reason: reason} }
