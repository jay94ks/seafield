// SPDX-License-Identifier: Apache-2.0

// Package dnsrecords is the shape, checks and delta edits of a domain's
// records: Domain → Record → Slot (devel/design/dns-records.md). It holds
// no state; the control/dns-records book stores the documents and resolves
// SourceNode slots against the committed nodes.
package dnsrecords

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Kinds of record (0.1.0 range; srv and caa come later).
const (
	KindHostV4 = "host-v4" // A
	KindHostV6 = "host-v6" // AAAA
	KindCNAME  = "cname"
	KindTXT    = "txt"
	KindMX     = "mx"
)

// Limits (tech lead 2026-12-01).
const (
	DefaultTTL     = 300
	MinTTL         = 5
	MaxTTL         = 3600
	MaxRecords     = 1024
	MaxSlots       = 32
	MaxText        = 2048
	MaxDocumentLen = 512 << 10
)

// Refusal codes; every refusal is an *Error carrying one.
const (
	CodeDomainUnknown   = "DNS_DOMAIN_UNKNOWN"
	CodeInvalid         = "DNS_RECORD_INVALID"
	CodeTTLRange        = "DNS_RECORD_TTL_RANGE"
	CodeConflict        = "DNS_RECORD_CONFLICT"
	CodeFull            = "DNS_RECORDS_FULL"
	CodeRecordUnknown   = "DNS_RECORD_UNKNOWN"
	CodeSlotUnknown     = "DNS_SLOT_UNKNOWN"
	CodeSourceNoAddress = "DNS_SLOT_SOURCE_NO_ADDRESS"
	CodeSourceNodeAdmin = "DNS_SLOT_SOURCE_NODE_ADMIN"
	CodeStale           = "DNS_RECORDS_STALE"
)

// Error is a typed refusal: Code, the record or slot it is about, and why.
type Error struct {
	Code, At, Why string
}

func (e *Error) Error() string {
	if e.At == "" {
		return e.Code + ": " + e.Why
	}
	return e.Code + " at " + e.At + ": " + e.Why
}

func refuse(code, at, why string, args ...any) *Error {
	return &Error{Code: code, At: at, Why: fmt.Sprintf(why, args...)}
}

// CodeOf is err's refusal code, or "".
func CodeOf(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return ""
}

// Record is one name and kind of a domain: its TTL (one per record, Jay
// 2026-12-01 15:41 KST) and its slots, each one value.
type Record struct {
	ID    string
	Name  string
	Kind  string
	TTL   uint32
	Slots []Slot
}

// Slot is one value of a record: written by hand (Manual, SourceText) or
// taken from a node's external addresses (SourceNode, admin only).
type Slot struct {
	ID         string
	Manual     bool
	SourceText *string `json:",omitempty"`
	SourceNode *string `json:",omitempty"`
	Priority   *uint16 `json:",omitempty"`
}

// Records are a domain's records, ID order.
type Records []Record

func (r Records) find(id string) int {
	return slices.IndexFunc(r, func(x Record) bool { return x.ID == id })
}

// validID is a record or slot ID: [a-z0-9-]{1,32}, no leading or trailing
// dash.
func validID(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ValidName is a record name relative to the zone: "@" for the apex, or
// lower-case labels ([a-z0-9_-], underscores for _dmarc and the like), the
// first label may be "*". At most 190 bytes, so name.domain stays a name.
func ValidName(s string) bool {
	if s == "@" {
		return true
	}
	if s == "" || len(s) > 190 {
		return false
	}
	for i, label := range strings.Split(s, ".") {
		if label == "*" && i == 0 {
			continue
		}
		if !validLabel(label, true) {
			return false
		}
	}
	return true
}

func validLabel(label string, underscore bool) bool {
	if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, c := range label {
		if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') && (!underscore || c != '_') {
			return false
		}
	}
	return true
}

// validHost is a target host name: lower-case labels, no trailing dot,
// at most 253 bytes.
func validHost(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !validLabel(label, true) {
			return false
		}
	}
	return strings.Contains(s, ".")
}

// Family is the address family a kind's SourceNode takes: 4, 6, or 0 when
// the kind takes no node.
func Family(kind string) int {
	switch kind {
	case KindHostV4:
		return 4
	case KindHostV6:
		return 6
	}
	return 0
}

// Check refuses a record that breaks the shape rules (kind, name, TTL,
// slot invariants and per-kind values). A TTL of 0 is filled with
// DefaultTTL by Normal, not here.
func Check(r Record) error {
	at := r.ID
	if !validID(r.ID) {
		return refuse(CodeInvalid, at, "record ID is [a-z0-9-]{1,32}")
	}
	if !ValidName(r.Name) {
		return refuse(CodeInvalid, at, "name %q", r.Name)
	}
	switch r.Kind {
	case KindHostV4, KindHostV6, KindCNAME, KindTXT, KindMX:
	default:
		return refuse(CodeInvalid, at, "kind %q", r.Kind)
	}
	if r.TTL < MinTTL || r.TTL > MaxTTL {
		return refuse(CodeTTLRange, at, "TTL is %d to %d seconds", MinTTL, MaxTTL)
	}
	if len(r.Slots) == 0 {
		return refuse(CodeInvalid, at, "a record has at least one slot")
	}
	if len(r.Slots) > MaxSlots {
		return refuse(CodeFull, at, "at most %d slots", MaxSlots)
	}
	if r.Kind == KindCNAME && len(r.Slots) != 1 {
		return refuse(CodeInvalid, at, "a cname has exactly one slot")
	}
	seen := map[string]bool{}
	for _, s := range r.Slots {
		if seen[s.ID] {
			return refuse(CodeInvalid, at+"/"+s.ID, "slot ID repeats")
		}
		seen[s.ID] = true
		if err := CheckSlot(r.Kind, s); err != nil {
			e := err.(*Error)
			e.At = at + "/" + s.ID
			return e
		}
	}
	return nil
}

// CheckSlot refuses a slot that breaks its kind's rules.
func CheckSlot(kind string, s Slot) error {
	if !validID(s.ID) {
		return refuse(CodeInvalid, s.ID, "slot ID is [a-z0-9-]{1,32}")
	}
	if s.Manual != (s.SourceText != nil) || s.Manual == (s.SourceNode != nil) {
		return refuse(CodeInvalid, s.ID, "a slot is Manual with SourceText, or names a SourceNode")
	}
	if (kind == KindMX) != (s.Priority != nil) {
		return refuse(CodeInvalid, s.ID, "Priority is for mx, and an mx slot needs one")
	}
	if s.SourceNode != nil {
		if Family(kind) == 0 {
			return refuse(CodeInvalid, s.ID, "a %s slot takes no node", kind)
		}
		if n := *s.SourceNode; n == "" || len(n) > 64 || strings.ContainsAny(n, " /\x00") {
			return refuse(CodeInvalid, s.ID, "node name")
		}
		return nil
	}
	v := *s.SourceText
	switch kind {
	case KindHostV4, KindHostV6:
		a, err := netip.ParseAddr(v)
		if err != nil || a.Zone() != "" || a.String() != v || (Family(kind) == 4) != a.Is4() {
			return refuse(CodeInvalid, s.ID, "%q is no IPv%d address", v, Family(kind))
		}
	case KindCNAME, KindMX:
		if !validHost(v) {
			return refuse(CodeInvalid, s.ID, "%q is no host name", v)
		}
	case KindTXT:
		if v == "" || len(v) > MaxText {
			return refuse(CodeInvalid, s.ID, "text is 1 to %d bytes", MaxText)
		}
	}
	return nil
}

// Normal fills a record's defaults (TTL 0 is DefaultTTL) and sorts its
// slots by ID.
func Normal(r Record) Record {
	if r.TTL == 0 {
		r.TTL = DefaultTTL
	}
	r.Slots = slices.Clone(r.Slots)
	slices.SortFunc(r.Slots, func(a, b Slot) int { return strings.Compare(a.ID, b.ID) })
	return r
}

// Change is one delta (devel/design/dns-records.md section 3); which
// fields it uses depends on Op.
type Change struct {
	Op     string
	Record *Record `json:",omitempty"` // record-add, record-set
	ID     string  `json:",omitempty"` // record-remove, slot-*: the record
	Slot   *Slot   `json:",omitempty"` // slot-add, slot-set
	SlotID string  `json:",omitempty"` // slot-remove
}

// Delta ops.
const (
	OpRecordAdd    = "record-add"
	OpRecordSet    = "record-set"
	OpRecordRemove = "record-remove"
	OpSlotAdd      = "slot-add"
	OpSlotSet      = "slot-set"
	OpSlotRemove   = "slot-remove"
)

// Apply is records after change. It checks the shape, the per-domain rules
// (one (Name, Kind), a cname alone at its name, the limits) and the IDs.
// A node a slot names is checked by the caller (it needs the members).
func Apply(r Records, c Change) (Records, error) {
	out := slices.Clone(r)
	switch c.Op {
	case OpRecordAdd, OpRecordSet:
		if c.Record == nil {
			return r, refuse(CodeInvalid, "", "%s needs a Record", c.Op)
		}
		rec := Normal(*c.Record)
		if err := Check(rec); err != nil {
			return r, err
		}
		i := out.find(rec.ID)
		switch {
		case c.Op == OpRecordAdd && i >= 0:
			return r, refuse(CodeConflict, rec.ID, "record ID exists")
		case c.Op == OpRecordAdd:
			if len(out) >= MaxRecords {
				return r, refuse(CodeFull, rec.ID, "at most %d records", MaxRecords)
			}
			out = append(out, rec)
		case i < 0:
			return r, refuse(CodeRecordUnknown, rec.ID, "no such record")
		default:
			out[i] = rec
		}
	case OpRecordRemove:
		i := out.find(c.ID)
		if i < 0 {
			return r, refuse(CodeRecordUnknown, c.ID, "no such record")
		}
		out = slices.Delete(out, i, i+1)
	case OpSlotAdd, OpSlotSet, OpSlotRemove:
		i := out.find(c.ID)
		if i < 0 {
			return r, refuse(CodeRecordUnknown, c.ID, "no such record")
		}
		rec := out[i]
		rec.Slots = slices.Clone(rec.Slots)
		id := c.SlotID
		if c.Op != OpSlotRemove {
			if c.Slot == nil {
				return r, refuse(CodeInvalid, c.ID, "%s needs a Slot", c.Op)
			}
			id = c.Slot.ID
		}
		j := slices.IndexFunc(rec.Slots, func(s Slot) bool { return s.ID == id })
		switch {
		case c.Op == OpSlotAdd && j >= 0:
			return r, refuse(CodeConflict, c.ID+"/"+id, "slot ID exists")
		case c.Op == OpSlotAdd:
			if len(rec.Slots) >= MaxSlots {
				return r, refuse(CodeFull, c.ID, "at most %d slots", MaxSlots)
			}
			rec.Slots = append(rec.Slots, *c.Slot)
		case j < 0:
			return r, refuse(CodeSlotUnknown, c.ID+"/"+id, "no such slot")
		case c.Op == OpSlotSet:
			rec.Slots[j] = *c.Slot
		default:
			if len(rec.Slots) == 1 {
				return r, refuse(CodeInvalid, c.ID+"/"+id, "the last slot goes with its record (record-remove)")
			}
			rec.Slots = slices.Delete(rec.Slots, j, j+1)
		}
		rec = Normal(rec)
		if err := Check(rec); err != nil {
			return r, err
		}
		out[i] = rec
	default:
		return r, refuse(CodeInvalid, "", "unknown op %q", c.Op)
	}
	slices.SortFunc(out, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	if err := checkSet(out); err != nil {
		return r, err
	}
	if raw, _ := json.Marshal(out); len(raw) > MaxDocumentLen {
		return r, refuse(CodeFull, "", "the domain's records are over %d bytes", MaxDocumentLen)
	}
	return out, nil
}

// checkSet: one record per (Name, Kind), a cname alone at its name.
func checkSet(r Records) error {
	kinds := map[string]map[string]string{}
	for _, rec := range r {
		at := kinds[rec.Name]
		if at == nil {
			at = map[string]string{}
			kinds[rec.Name] = at
		}
		if other, ok := at[rec.Kind]; ok {
			return refuse(CodeConflict, rec.ID, "record %s already has %s %s", other, rec.Name, rec.Kind)
		}
		at[rec.Kind] = rec.ID
	}
	for name, at := range kinds {
		if id, ok := at[KindCNAME]; ok && len(at) > 1 {
			return refuse(CodeConflict, id, "a cname at %s cannot share the name with another kind", name)
		}
	}
	return nil
}

// Stored checks a stored document's records (all rules Apply keeps).
func Stored(r Records) error {
	if len(r) > MaxRecords {
		return refuse(CodeFull, "", "too many records")
	}
	for i, rec := range r {
		if err := Check(rec); err != nil {
			return err
		}
		if i > 0 && r[i-1].ID >= rec.ID {
			return refuse(CodeInvalid, rec.ID, "records out of order")
		}
		if !slices.IsSortedFunc(rec.Slots, func(a, b Slot) int { return strings.Compare(a.ID, b.ID) }) {
			return refuse(CodeInvalid, rec.ID, "slots out of order")
		}
	}
	return checkSet(r)
}

// Nodes are the node names the slots of r name.
func (r Records) Nodes() []string {
	var out []string
	for _, rec := range r {
		for _, s := range rec.Slots {
			if s.SourceNode != nil {
				out = append(out, *s.SourceNode)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Unresolved reasons of a SourceNode slot.
const (
	NodeGone      = "node-gone"
	NodeNoAddress = "node-no-address"
)

// Resolution is one slot's values: Resolved, or why there are none.
type Resolution struct {
	Resolved   []string `json:",omitempty"`
	Unresolved string   `json:",omitempty"`
}

// Resolve gives each slot its values ("<record>/<slot>"). addresses maps a
// member node to its external addresses; a node missing from it is gone.
func Resolve(r Records, addresses map[string][]netip.Addr) map[string]Resolution {
	out := map[string]Resolution{}
	for _, rec := range r {
		for _, s := range rec.Slots {
			key := rec.ID + "/" + s.ID
			if s.SourceNode == nil {
				out[key] = Resolution{Resolved: []string{*s.SourceText}}
				continue
			}
			list, ok := addresses[*s.SourceNode]
			if !ok {
				out[key] = Resolution{Unresolved: NodeGone}
				continue
			}
			values := FamilyAddresses(list, Family(rec.Kind))
			if len(values) == 0 {
				out[key] = Resolution{Unresolved: NodeNoAddress}
				continue
			}
			out[key] = Resolution{Resolved: values}
		}
	}
	return out
}

// FamilyAddresses are the usable addresses of one family (4 or 6),
// sorted, without repeats and without unspecified addresses.
func FamilyAddresses(list []netip.Addr, family int) []string {
	var out []string
	for _, a := range list {
		a = a.Unmap()
		if !a.IsValid() || a.IsUnspecified() || (family == 4) != a.Is4() {
			continue
		}
		out = append(out, a.String())
	}
	slices.Sort(out)
	return slices.Compact(out)
}
