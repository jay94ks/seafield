// SPDX-License-Identifier: Apache-2.0

// Package tree is the ingress mapping tree: mappables (host, port branch,
// path branch) and slots (leaves), the address-driven automatic split, the
// request match, and the Routable extension point. It is pure: the sfcd
// book (control) stores it and every ingress node builds its spec from it,
// so the same records give the same tree everywhere.
//
// Design: devel/design/ingress-mappable-slots.md.
package tree

import "fmt"

// Code is a stable refusal code; sfcli and sfc-web map it to wording.
type Code string

// The refusal codes of the tree (one list, sfcd owns it).
const (
	CodeInvalid          Code = "INGRESS_TREE_INVALID"
	CodeOpNotAllowed     Code = "INGRESS_OP_NOT_ALLOWED"
	CodeSlotIsTarget     Code = "INGRESS_SLOT_IS_TARGET"
	CodeSlotTaken        Code = "INGRESS_SLOT_TAKEN"
	CodeSlotUnknown      Code = "INGRESS_SLOT_UNKNOWN"
	CodeSlotInUse        Code = "INGRESS_SLOT_IN_USE"
	CodeManualConflict   Code = "INGRESS_MANUAL_CONFLICT"
	CodeAutoOwned        Code = "INGRESS_AUTO_OWNED"
	CodeHostConflict     Code = "INGRESS_HOST_CONFLICT"
	CodeMappableReserved Code = "INGRESS_MAPPABLE_RESERVED"
	CodeRoutableUnknown  Code = "INGRESS_ROUTABLE_UNKNOWN"
	CodeConfigUnknown    Code = "INGRESS_ROUTABLE_CONFIG_UNKNOWN"
	CodePortOverlap      Code = "INGRESS_PORT_OVERLAP"
	CodePortSecurity     Code = "INGRESS_PORT_SECURITY_MISMATCH"
	CodePortProtocol     Code = "INGRESS_PORT_PROTOCOL_MISMATCH"
	CodePortNotListened  Code = "INGRESS_PORT_NOT_LISTENED"
	CodePortNotPermitted Code = "INGRESS_PORT_NOT_PERMITTED"
	CodeVPNNotPermitted  Code = "INGRESS_VPN_NOT_PERMITTED"
	CodeDomainUnknown    Code = "INGRESS_DOMAIN_UNKNOWN"
	CodeNotOwner         Code = "INGRESS_NOT_OWNER"
	CodePatternChild     Code = "INGRESS_PATTERN_HAS_CHILD"
	CodeStale            Code = "INGRESS_REVISION_STALE"
	CodePlacementInvalid Code = "INGRESS_PLACEMENT_INVALID"
)

// Error is a refusal with its code and the address or ID it is about.
type Error struct {
	Code Code
	At   string
	Why  string
}

func (e *Error) Error() string {
	if e.At == "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Why)
	}
	return fmt.Sprintf("%s at %s: %s", e.Code, e.At, e.Why)
}

func refuse(code Code, at, why string, args ...any) *Error {
	return &Error{Code: code, At: at, Why: fmt.Sprintf(why, args...)}
}

// CodeOf is err's refusal code, or "" when err is not a tree refusal.
func CodeOf(err error) Code {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return ""
}
