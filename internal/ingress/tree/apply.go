// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// Actor is who sends a change. Admin is a cluster manager. Auto is set
// when a definition builds the change (an app or standalone deploy, By
// `app/<name>`): it may only write its own Auto records. System is sfcd or
// the web automation account writing reserved places (ACME).
type Actor struct {
	Owner  Owner
	Admin  bool
	Auto   *Auto
	System bool
	// ReserveSeafield refuses an op whose address is at or under
	// SeafieldPath (INGRESS_MAPPABLE_RESERVED). The FSM always sets it (0.1.0
	// baseline).
	ReserveSeafield bool
	// StampSince makes domain-add record the new domain's generation
	// (Point.Since). The FSM always sets it (0.1.0 baseline).
	StampSince bool
	// User and At are the signed operation's user and time, recorded on
	// what asks for a decision (a Pending host).
	User string
	At   int64
	// Ports is the administrator's port permit book: an L4 seat (tcp or udp
	// on a node) is created only where the tenant holds the port in it. nil
	// grants nothing.
	Ports PortGrants
	// VPN is the virtual apps book: a udp seat serving ingress/vpn is
	// admitted only for an app of the acting tenant whose entrances list the
	// seat's node. nil admits no such seat.
	VPN VPNEntrances
	// Note receives the detail of a refusal that has one the committed text
	// does not carry (AdmitL4's tenant, node, port and the grants checked),
	// for the node's log. It never changes a verdict.
	Note func(string)
}

// Op is one delta. Address (sfcli ADDR form) or Slot names the place;
// Value is the op's own payload.
type Op struct {
	Op      string
	Address string          `json:",omitempty"`
	Slot    string          `json:",omitempty"`
	Entry   string          `json:",omitempty"`
	Value   json.RawMessage `json:",omitempty"`
}

// The ops of ingress-tree-change (design: 동작 목록), plus enable and
// switch for ingress-slot-enable and ingress-slot-switch.
const (
	OpSlotAdd        = "slot-add"
	OpSlotUpdate     = "slot-update"
	OpSlotRemove     = "slot-remove"
	OpEntryAdd       = "entry-add"
	OpEntryUpdate    = "entry-update"
	OpEntryRemove    = "entry-remove"
	OpPatternReorder = "pattern-reorder"
	OpErrorAdd       = "error-add"
	OpErrorRemove    = "error-remove"
	OpDisabledSet    = "disabled-set"
	OpAliasAdd       = "alias-add"
	OpAliasRemove    = "alias-remove"
	OpCertSet        = "cert-set"
	OpPortAdd        = "port-add"
	OpPortUpdate     = "port-update"
	OpPortRemove     = "port-remove"
	OpPin            = "pin"
	OpUnpin          = "unpin"
	OpDelegate       = "delegate"
	OpRoutableSet    = "routable-set"
	OpACMEReserve    = "acme-reserve"
	OpACMERelease    = "acme-release"
	OpDomainAdd      = "domain-add"
	OpDomainRemove   = "domain-remove"
	OpDomainRequest  = "domain-request"
	OpDomainApprove  = "domain-approve"
	OpDomainReject   = "domain-reject"
	OpPlacementSet   = "placement-set"
	OpMinimalErrors  = "minimal-errors-set"
	OpEnable         = "enable"
	OpSwitch         = "switch"
)

// ACMEPath is the reserved HTTP-01 path.
const ACMEPath = "/.well-known/acme-challenge"

// SeafieldPath is Seafield's own static path (Jay 2026-12-01). Unlike
// /.well-known, nothing can be mapped at or under it: ingress answers it
// itself on every host before the tree (errorpage.Prefix).
const SeafieldPath = "/.seafield"

// A slot's Recheck bounds, in seconds (Jay 2026-12-01: default 3 minutes,
// 10 seconds to 5 minutes).
const (
	RecheckDefault = 180
	RecheckMin     = 10
	RecheckMax     = 300
)

// SeafieldReserved reports whether path is SeafieldPath or under it.
// Address.Normal and stored-tree validation do not refuse it (development builds
// before the reservation accepted such paths); Apply refuses it for an actor with
// ReserveSeafield, and app plans refuse it before submission.
func SeafieldReserved(path string) bool {
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return seg == strings.TrimPrefix(SeafieldPath, "/")
}

// Payloads.
type (
	// SlotValue is slot-add / slot-update (slot-update replaces these
	// fields; entries go through the entry ops once the slot exists).
	SlotValue struct {
		Kind     string
		Internal bool            `json:",omitempty"`
		Name     string          `json:",omitempty"`
		Order    int             `json:",omitempty"`
		Off      bool            `json:",omitempty"`
		Entries  []Entry         `json:",omitempty"`
		Rotation *Rotation       `json:",omitempty"`
		Limits   json.RawMessage `json:",omitempty"`
		Recheck  uint16          `json:",omitempty"`
		Static   *Static         `json:",omitempty"`
		Redirect *Redirect       `json:",omitempty"`
		Disabled *Disabled       `json:",omitempty"`
	}
	// PlaceValue names a mappable: its kind at Address.
	PlaceValue struct {
		Kind string `json:",omitempty"`
	}
	ReorderValue struct {
		Before string `json:",omitempty"`
		After  string `json:",omitempty"`
	}
	ErrorValue struct {
		Kind  string    `json:",omitempty"`
		Rule  ErrorRule `json:",omitempty"`
		Index int       `json:",omitempty"`
	}
	DisabledValue struct {
		Kind     string    `json:",omitempty"`
		Disabled *Disabled `json:",omitempty"`
	}
	AliasValue    struct{ Alias string }
	CertValue     struct{ Certificates []CertSelector }
	PortValue     struct{ Ports []Port }
	DelegateValue struct {
		Kind  string
		Owner Owner
	}
	// PlacementValue sets which nodes and gateways serve a mappable (its
	// kind at Address) and what is below it; empty clears it.
	PlacementValue struct {
		Kind      string
		Placement []Place `json:",omitempty"`
	}
	// MinimalErrorsValue turns "오류 정보 노출 최소화" on or off for a
	// host:port (a port mappable).
	MinimalErrorsValue struct {
		On bool `json:",omitempty"`
	}
	RoutableValue struct {
		Kind     string
		Routable *RoutableRef
	}
	DomainValue struct {
		Owner Owner `json:",omitempty"`
	}
	EnableValue struct {
		Kind string `json:",omitempty"`
		On   bool
	}
	SwitchValue struct {
		Off, On []string
	}
)

// Result is a change applied: the new records and the IDs written
// (removed ones included), sorted.
type Result struct {
	Tree     Tree
	Changed  []string
	Warnings []string
}

type applier struct {
	t        Tree
	actor    Actor
	revision uint64
	changed  map[string]bool
	warnings []string
}

// Apply runs ops in order as actor, stamping changed records with
// revision. Nothing is written on a refusal.
func Apply(t Tree, actor Actor, ops []Op, revision uint64) (Result, error) {
	a := &applier{t: t.Clone(), actor: actor, revision: revision, changed: map[string]bool{}}
	if a.t.Points == nil {
		a.t.Points = map[string]Point{}
	}
	if a.t.Slots == nil {
		a.t.Slots = map[string]Slot{}
	}
	for _, op := range ops {
		if actor.ReserveSeafield && op.Address != "" {
			if at, err := ParseAddress(op.Address); err == nil && SeafieldReserved(at.Path) {
				return Result{}, refuse(CodeMappableReserved, op.Address, "%s is Seafield's own static path; nothing can be mapped there", SeafieldPath)
			}
		}
		if err := a.op(op); err != nil {
			return Result{}, err
		}
	}
	if err := Validate(a.t); err != nil {
		return Result{}, err
	}
	out := Result{Tree: a.t, Warnings: a.warnings}
	for id := range a.changed {
		out.Changed = append(out.Changed, id)
	}
	sort.Strings(out.Changed)
	return out, nil
}

func decode[T any](op Op) (T, error) {
	var v T
	if len(op.Value) != 0 {
		d := json.NewDecoder(strings.NewReader(string(op.Value)))
		d.DisallowUnknownFields()
		if err := d.Decode(&v); err != nil {
			return v, refuse(CodeInvalid, op.Address, "%s value: %v", op.Op, err)
		}
	}
	return v, nil
}

func (a *applier) setSlot(s Slot) {
	s.Revision = a.revision
	a.t.Slots[s.ID] = s
	a.changed[s.ID] = true
}

func (a *applier) dropSlot(id string) {
	delete(a.t.Slots, id)
	a.changed[id] = true
}

func (a *applier) setPoint(p Point) {
	p.Revision = a.revision
	a.t.Points[p.ID] = p
	a.changed[p.ID] = true
}

func (a *applier) dropPoint(id string) {
	delete(a.t.Points, id)
	a.changed[id] = true
}

// slotFor finds the slot op names (by ID, or by address).
func (a *applier) slotFor(op Op, internal bool, name string) (Slot, Address, bool, error) {
	if op.Slot != "" {
		s, ok := a.t.Slots[op.Slot]
		if !ok {
			return Slot{}, Address{}, false, refuse(CodeSlotUnknown, op.Slot, "no such slot")
		}
		return s, s.Address, true, nil
	}
	addr, err := ParseAddress(op.Address)
	if err != nil {
		return Slot{}, Address{}, false, err
	}
	s, ok := a.t.Slots[SlotID(addr, internal, name)]
	return s, addr, ok, nil
}

// ownerAt is the owner of the deepest point covering a, and whether a
// reserved point covers it.
func (a *applier) ownerAt(addr Address) (Owner, bool, bool) {
	return deepestOwner(a.t.Points, addr)
}

// deepestOwner is ownerAt over any set of points (admission and the
// permission of a stored slot read the same place).
func deepestOwner(points map[string]Point, addr Address) (Owner, bool, bool) {
	var best *Point
	depth := -1
	reserved := false
	for _, p := range points {
		d, ok := covers(p, addr)
		if !ok {
			continue
		}
		if p.Reserved {
			reserved = true
		}
		if d > depth {
			pp := p
			best, depth = &pp, d
		}
	}
	if best == nil {
		return Owner{}, reserved, false
	}
	return best.Owner, reserved, true
}

// covers reports whether point p covers address a, and how deep it is.
func covers(p Point, a Address) (int, bool) {
	switch p.Kind {
	case PointHost:
		if !under(hostBase(a.Host), p.Address.Host) && a.Host != p.Address.Host {
			return 0, false
		}
		return len(hostLabels(p.Address.Host)) * 1000, true
	case PointPort:
		if a.Host != p.Address.Host || a.PortKey() != p.Address.PortKey() {
			return 0, false
		}
		return len(hostLabels(p.Address.Host))*1000 + 500, true
	case PointPath:
		if a.Host != p.Address.Host || a.PortKey() != p.Address.PortKey() {
			return 0, false
		}
		ps, as := segments(p.Address.Path), segments(a.Path)
		if len(ps) > len(as) || !slices.Equal(ps, as[:len(ps)]) {
			return 0, false
		}
		return len(hostLabels(p.Address.Host))*1000 + 501 + len(ps), true
	}
	return 0, false
}

// allowed reports whether the actor may write under owner o.
func (a *applier) allowed(o Owner) bool {
	if a.actor.Admin || a.actor.System {
		return true
	}
	return ownerMayWriteUnder(a.actor.Owner, o)
}

// ownerMayWriteUnder is the write rule for a tenant or app actor: who may
// write under a place owned by o. A cluster-owned place is never theirs.
// Admission and Permitted (the permission of a stored slot) share it.
func ownerMayWriteUnder(actor, o Owner) bool {
	switch {
	case o.Kind == OwnerCluster:
		return false
	case actor.Kind == OwnerTenant:
		return o.Tenant == actor.Tenant
	case actor.Kind == OwnerApp:
		return o.Tenant == actor.Tenant && (o.Kind == OwnerTenant || o.App == actor.App)
	}
	return false
}

// mayWrite checks owner, domain and reservation for a write at addr.
func (a *applier) mayWrite(addr Address) (Owner, error) {
	if addr.L4() {
		return a.mayWriteL4(addr)
	}
	o, reserved, ok := a.ownerAt(addr)
	if !ok {
		return Owner{}, refuse(CodeDomainUnknown, addr.String(), "no registered domain covers the host")
	}
	if reserved && !a.actor.System {
		return Owner{}, refuse(CodeMappableReserved, addr.String(), "reserved place")
	}
	if p := a.pendingAt(addr); p {
		return Owner{}, refuse(CodeNotOwner, addr.String(), "host waits for approval")
	}
	if !a.allowed(o) {
		return Owner{}, refuse(CodeNotOwner, addr.String(), "not the owner")
	}
	return o, nil
}

// mayWriteL4 is mayWrite for a tcp or udp seat. It has no domain: the seat
// belongs to the tenant that made it (its existing slot or point says so),
// and a new one to the acting tenant. Creating one needs the port grant
// (admitL4); editing or removing one does not, so a revoked grant never
// strands a record the tenant must still be able to delete.
func (a *applier) mayWriteL4(addr Address) (Owner, error) {
	var o Owner
	if s, ok := a.t.Slots[SlotID(addr, false, "")]; ok {
		o = s.Owner
	} else if p, ok := a.t.Points[PointID(addr.Proto, addr)]; ok {
		o = p.Owner
	} else if t := a.actor.Owner.Tenant; t != "" {
		o = Owner{Kind: OwnerTenant, Tenant: t}
	}
	if o.Tenant == "" {
		return Owner{}, refuse(CodeNotOwner, addr.String(), "an L4 seat is written for a tenant")
	}
	if !a.allowed(o) {
		return Owner{}, refuse(CodeNotOwner, addr.String(), "not the owner")
	}
	return o, nil
}

// admitL4 checks the port grant for a seat the actor is about to create.
func (a *applier) admitL4(addr Address) error {
	detail, err := AdmitL4(a.actor.Owner.Tenant, addr, a.actor.Ports)
	if err != nil && a.actor.Note != nil {
		a.actor.Note(detail)
	}
	return err
}

func (a *applier) pendingAt(addr Address) bool { return pendingCovers(a.t.Points, addr) }

func pendingCovers(points map[string]Point, addr Address) bool {
	for _, p := range points {
		if p.Pending {
			if _, ok := covers(p, addr); ok {
				return true
			}
		}
	}
	return false
}

// slotOwner is the owner a new slot gets: the acting app for a definition,
// else the owner of the place.
func (a *applier) slotOwner(place Owner) Owner {
	if a.actor.Owner.Kind == OwnerApp {
		return a.actor.Owner
	}
	return place
}

// guardAuto applies the Auto rules to a write of slot s (exists false for
// a new one). A definition only writes its own Auto records; a person
// never edits Auto records (only enable, switch and holds).
func (a *applier) guardAuto(s Slot, exists bool) error {
	if !exists {
		return nil
	}
	if a.actor.Auto != nil {
		if s.Auto == nil {
			return refuse(CodeManualConflict, s.Address.String(), "a manual slot is at this address")
		}
		if s.Auto.By != a.actor.Auto.By {
			return refuse(CodeSlotTaken, s.Address.String(), "taken by %s", s.Auto.By)
		}
		return nil
	}
	if s.Auto != nil && !a.actor.System {
		return refuse(CodeAutoOwned, s.Address.String(), "built by %s: change its definition", s.Auto.By)
	}
	return nil
}

func (a *applier) stamp() *Auto {
	if a.actor.Auto == nil {
		return nil
	}
	return &Auto{By: a.actor.Auto.By, Revision: a.revision}
}

func (a *applier) op(op Op) error {
	switch op.Op {
	case OpSlotAdd, OpSlotUpdate:
		v, err := decode[SlotValue](op)
		if err != nil {
			return err
		}
		s, addr, exists, err := a.slotFor(op, v.Internal, v.Name)
		if err != nil {
			return err
		}
		if op.Op == OpSlotAdd && exists && a.actor.Auto == nil {
			return refuse(CodeSlotTaken, addr.String(), "a slot is already here")
		}
		if op.Op == OpSlotUpdate && !exists {
			return refuse(CodeSlotUnknown, addr.String(), "no slot here")
		}
		if err := a.guardAuto(s, exists); err != nil {
			return err
		}
		place, err := a.mayWrite(addr)
		if err != nil {
			return err
		}
		if addr.L4() && !exists {
			if err := a.admitL4(addr); err != nil {
				return err
			}
		}
		if exists && s.Kind != v.Kind {
			return refuse(CodeOpNotAllowed, addr.String(), "a %s slot cannot become %s: remove it and add it again", s.Kind, v.Kind)
		}
		n := Slot{ID: SlotID(addr, v.Internal, v.Name), Address: addr, Owner: a.slotOwner(place), Kind: v.Kind, Internal: v.Internal, Name: v.Name,
			Order: v.Order, Off: v.Off, Rotation: v.Rotation, Limits: v.Limits, Recheck: v.Recheck, Static: v.Static, Redirect: v.Redirect, Disabled: v.Disabled, Auto: a.stamp()}
		if exists {
			n.Errors, n.Off = s.Errors, s.Off
			if a.actor.Auto != nil {
				n.Entries = mergeAutoEntries(s.Entries, v.Entries, n.Auto)
			} else {
				n.Entries = s.Entries
			}
		} else {
			for _, e := range v.Entries {
				if e.ID == "" {
					e.ID = EntryID(e.Target)
				}
				e.Auto = n.Auto
				n.Entries = append(n.Entries, e)
			}
		}
		a.setSlot(n)
	case OpSlotRemove:
		s, addr, exists, err := a.slotFor(op, false, "")
		if err != nil {
			return err
		}
		if !exists {
			if a.actor.Auto != nil {
				return nil
			}
			return refuse(CodeSlotUnknown, addr.String(), "no slot here")
		}
		if a.actor.Auto != nil && (s.Auto == nil || s.Auto.By != a.actor.Auto.By) {
			// removal is recovery: never refused, a slot not ours stays
			a.warnings = append(a.warnings, "kept "+addr.String())
			return nil
		}
		if err := a.guardAuto(s, true); err != nil {
			return err
		}
		if _, err := a.mayWrite(s.Address); err != nil && !a.actor.System {
			return err
		}
		if a.actor.Auto == nil {
			if by := a.errorRefs(s.ID); by != "" {
				return refuse(CodeSlotInUse, addr.String(), "error rule of %s sends here", by)
			}
		}
		a.dropSlot(s.ID)
	case OpEntryAdd, OpEntryUpdate, OpEntryRemove:
		return a.entryOp(op)
	case OpPatternReorder:
		return a.reorder(op)
	case OpErrorAdd, OpErrorRemove, OpDisabledSet:
		return a.ruleOp(op)
	case OpEnable:
		return a.enable(op)
	case OpSwitch:
		return a.switchEntries(op)
	default:
		return a.pointOp(op)
	}
	return nil
}

// mergeAutoEntries keeps the state (on/off, weight) of entries a definition
// writes again (Replacement keeps them, design: 단독 컨테이너).
func mergeAutoEntries(old, written []Entry, auto *Auto) []Entry {
	prior := map[string]Entry{}
	for _, e := range old {
		prior[e.ID] = e
	}
	var out []Entry
	for _, e := range written {
		if e.ID == "" {
			e.ID = EntryID(e.Target)
		}
		if p, ok := prior[e.ID]; ok {
			e.Off = p.Off
		}
		e.Auto = auto
		out = append(out, e)
	}
	return out
}

func (a *applier) errorRefs(slot string) string {
	for _, s := range a.t.Slots {
		for _, r := range s.Errors {
			if ruleSends(r, slot) {
				return s.Address.String()
			}
		}
	}
	for _, p := range a.t.Points {
		for _, r := range p.Errors {
			if ruleSends(r, slot) {
				return p.Address.String()
			}
		}
	}
	return ""
}

func ruleSends(r ErrorRule, slot string) bool {
	if r.To == slot {
		return true
	}
	for _, t := range r.Types {
		if t.To == slot {
			return true
		}
	}
	return false
}

func (a *applier) entryOp(op Op) error {
	s, addr, exists, err := a.slotFor(op, false, "")
	if err != nil {
		return err
	}
	if !exists {
		return refuse(CodeSlotUnknown, addr.String(), "no slot here")
	}
	if s.Kind != SlotBalance {
		return refuse(CodeOpNotAllowed, addr.String(), "%s on a %s slot", op.Op, s.Kind)
	}
	if err := a.guardAuto(s, true); err != nil {
		return err
	}
	if _, err := a.mayWrite(s.Address); err != nil {
		return err
	}
	s.Entries = slices.Clone(s.Entries)
	switch op.Op {
	case OpEntryAdd, OpEntryUpdate:
		e, err := decode[Entry](op)
		if err != nil {
			return err
		}
		if e.ID == "" {
			e.ID = EntryID(e.Target)
		}
		e.Auto = a.stamp()
		i := slices.IndexFunc(s.Entries, func(x Entry) bool { return x.ID == e.ID })
		switch {
		case op.Op == OpEntryAdd && i >= 0:
			return refuse(CodeSlotTaken, addr.String(), "entry %s exists", e.ID)
		case op.Op == OpEntryUpdate && i < 0:
			return refuse(CodeSlotUnknown, addr.String(), "no entry %s", e.ID)
		case i >= 0:
			s.Entries[i] = e
		default:
			s.Entries = append(s.Entries, e)
		}
	case OpEntryRemove:
		i := slices.IndexFunc(s.Entries, func(x Entry) bool { return x.ID == op.Entry })
		if i < 0 {
			return refuse(CodeSlotUnknown, addr.String(), "no entry %s", op.Entry)
		}
		s.Entries = slices.Delete(s.Entries, i, i+1)
	}
	a.setSlot(s)
	return nil
}

func (a *applier) reorder(op Op) error {
	s, addr, exists, err := a.slotFor(op, false, "")
	if err != nil {
		return err
	}
	if !exists || !IsPattern(lastSegment(s.Address)) || lastSegment(s.Address) == "*" {
		return refuse(CodeOpNotAllowed, addr.String(), "not a pattern slot")
	}
	if err := a.guardAuto(s, true); err != nil {
		return err
	}
	if _, err := a.mayWrite(s.Address); err != nil {
		return err
	}
	v, err := decode[ReorderValue](op)
	if err != nil {
		return err
	}
	// siblings: pattern slots with the same parent path
	parent := parentPath(s.Address)
	var sib []Slot
	for _, x := range a.t.Slots {
		if x.ID != s.ID && x.Address.Endpoint() == s.Address.Endpoint() && parentPath(x.Address) == parent && IsPattern(lastSegment(x.Address)) && lastSegment(x.Address) != "*" {
			sib = append(sib, x)
		}
	}
	sort.Slice(sib, func(i, j int) bool {
		return sib[i].Order < sib[j].Order || sib[i].Order == sib[j].Order && sib[i].ID < sib[j].ID
	})
	ref := v.Before
	if ref == "" {
		ref = v.After
	}
	at := slices.IndexFunc(sib, func(x Slot) bool { return x.ID == ref })
	if at < 0 {
		return refuse(CodeSlotUnknown, ref, "not a sibling pattern")
	}
	if v.After != "" {
		at++
	}
	order := append(append(slices.Clone(sib[:at]), s), sib[at:]...)
	for i, x := range order {
		if x.Order != i {
			x.Order = i
			a.setSlot(x)
		}
	}
	return nil
}

func lastSegment(a Address) string {
	seg := a.Segments()
	if len(seg) == 0 {
		return ""
	}
	return seg[len(seg)-1]
}

func parentPath(a Address) string {
	seg := a.Segments()
	if len(seg) == 0 {
		return "/"
	}
	return joinPath(seg[:len(seg)-1])
}

// target is a slot (op.Slot or a slot address) or a mappable (Kind set).
func (a *applier) ruleTarget(op Op, kind string) (*Slot, *Point, error) {
	if kind == "" {
		s, addr, exists, err := a.slotFor(op, false, "")
		if err != nil {
			return nil, nil, err
		}
		if !exists {
			return nil, nil, refuse(CodeSlotUnknown, addr.String(), "no slot here")
		}
		return &s, nil, nil
	}
	p, err := a.pointAt(op.Address, kind, true)
	return nil, p, err
}

// pointAt is the point of kind at address, made (pinned) when create.
func (a *applier) pointAt(address, kind string, create bool) (*Point, error) {
	addr, err := ParseAddress(address)
	if err != nil {
		return nil, err
	}
	if addr.L4() && kind != PointTCP && kind != PointUDP {
		return nil, refuse(CodeInvalid, address, "a %s mappable is not at an L4 seat", kind)
	}
	switch kind {
	case PointTCP, PointUDP:
		if !addr.L4() || addr.Proto != kind {
			return nil, refuse(CodeInvalid, address, "a %s point sits at a %s://NODE:PORT seat", kind, kind)
		}
	case PointHost:
		addr = Address{Host: addr.Host}
	case PointPort:
		addr.Path = "/"
	case PointPath:
	default:
		return nil, refuse(CodeInvalid, address, "mappable kind %q", kind)
	}
	id := PointID(kind, addr)
	if p, ok := a.t.Points[id]; ok {
		return &p, nil
	}
	if !create {
		return nil, refuse(CodeSlotUnknown, address, "no %s mappable here", kind)
	}
	if addr.L4() {
		o, err := a.mayWriteL4(addr)
		if err != nil {
			return nil, err
		}
		if err := a.admitL4(addr); err != nil {
			return nil, err
		}
		return &Point{ID: id, Kind: kind, Address: addr, Owner: o, Pinned: true}, nil
	}
	o, _, ok := a.ownerAt(addr)
	if !ok {
		return nil, refuse(CodeDomainUnknown, address, "no registered domain covers the host")
	}
	return &Point{ID: id, Kind: kind, Address: addr, Owner: o, Pinned: true}, nil
}

func (a *applier) ruleOp(op Op) error {
	switch op.Op {
	case OpDisabledSet:
		v, err := decode[DisabledValue](op)
		if err != nil {
			return err
		}
		s, p, err := a.ruleTarget(op, v.Kind)
		if err != nil {
			return err
		}
		if s != nil {
			if err := a.writeSlot(*s); err != nil {
				return err
			}
			s.Disabled = v.Disabled
			a.setSlot(*s)
			return nil
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		p.Disabled = v.Disabled
		a.setPoint(*p)
		return nil
	}
	v, err := decode[ErrorValue](op)
	if err != nil {
		return err
	}
	s, p, err := a.ruleTarget(op, v.Kind)
	if err != nil {
		return err
	}
	edit := func(rules []ErrorRule) ([]ErrorRule, error) {
		rules = slices.Clone(rules)
		if op.Op == OpErrorAdd {
			if !slices.ContainsFunc(append([]TypeRule{{To: v.Rule.To}}, v.Rule.Types...), func(t TypeRule) bool { return t.To != "" }) {
				return nil, refuse(CodeInvalid, op.Address, "error rule sends nowhere")
			}
			return append(rules, v.Rule), nil
		}
		if v.Index < 0 || v.Index >= len(rules) {
			return nil, refuse(CodeSlotUnknown, op.Address, "no error rule %d", v.Index)
		}
		return slices.Delete(rules, v.Index, v.Index+1), nil
	}
	if s != nil {
		if err := a.writeSlot(*s); err != nil {
			return err
		}
		if s.Errors, err = edit(s.Errors); err != nil {
			return err
		}
		a.setSlot(*s)
		return nil
	}
	if err := a.writePoint(*p); err != nil {
		return err
	}
	if p.Errors, err = edit(p.Errors); err != nil {
		return err
	}
	a.setPoint(*p)
	return nil
}

func (a *applier) writeSlot(s Slot) error {
	if err := a.guardAuto(s, true); err != nil {
		return err
	}
	_, err := a.mayWrite(s.Address)
	return err
}

func (a *applier) writePoint(p Point) error {
	if a.actor.Auto != nil {
		return refuse(CodeOpNotAllowed, p.Address.String(), "a definition does not change mappables")
	}
	if p.Reserved && !a.actor.System {
		return refuse(CodeMappableReserved, p.Address.String(), "reserved place")
	}
	if !a.allowed(p.Owner) {
		return refuse(CodeNotOwner, p.Address.String(), "not the owner")
	}
	return nil
}

// enable turns a slot, one of its entries, or a mappable on or off (the
// voted state). Allowed on Auto records: it is no edit.
func (a *applier) enable(op Op) error {
	v, err := decode[EnableValue](op)
	if err != nil {
		return err
	}
	if v.Kind != "" {
		p, err := a.pointAt(op.Address, v.Kind, true)
		if err != nil {
			return err
		}
		if !a.allowed(p.Owner) {
			return refuse(CodeNotOwner, op.Address, "not the owner")
		}
		p.Off = !v.On
		a.setPoint(*p)
		return nil
	}
	s, addr, exists, err := a.slotFor(op, false, "")
	if err != nil {
		return err
	}
	if !exists {
		return refuse(CodeSlotUnknown, addr.String(), "no slot here")
	}
	if !a.allowed(s.Owner) {
		if o, _, ok := a.ownerAt(s.Address); !ok || !a.allowed(o) {
			return refuse(CodeNotOwner, addr.String(), "not the owner")
		}
	}
	if op.Entry == "" {
		s.Off = !v.On
	} else {
		s.Entries = slices.Clone(s.Entries)
		i := slices.IndexFunc(s.Entries, func(x Entry) bool { return x.ID == op.Entry })
		if i < 0 {
			return refuse(CodeSlotUnknown, addr.String(), "no entry %s", op.Entry)
		}
		s.Entries[i].Off = !v.On
	}
	a.setSlot(s)
	return nil
}

func (a *applier) switchEntries(op Op) error {
	v, err := decode[SwitchValue](op)
	if err != nil {
		return err
	}
	for _, id := range v.Off {
		if err := a.enable(Op{Op: OpEnable, Address: op.Address, Slot: op.Slot, Entry: id, Value: json.RawMessage(`{"On":false}`)}); err != nil {
			return err
		}
	}
	for _, id := range v.On {
		if err := a.enable(Op{Op: OpEnable, Address: op.Address, Slot: op.Slot, Entry: id, Value: json.RawMessage(`{"On":true}`)}); err != nil {
			return err
		}
	}
	return nil
}
