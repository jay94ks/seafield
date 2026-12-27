// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"fmt"
	"slices"
	"strings"
)

// Validate checks every record and the tree's whole-tree rules (one port
// in one group per host, one fallback per branch, patterns last).
func Validate(t Tree) error {
	groups := map[string]map[string]bool{} // host → port keys
	addGroup := func(a Address) {
		if groups[a.Host] == nil {
			groups[a.Host] = map[string]bool{}
		}
		groups[a.Host][a.PortKey()] = true
	}
	fallback := map[string]string{}
	for _, key := range sortedKeys(t.Maintenance) {
		if err := validMaintenance(key, t.Maintenance[key]); err != nil {
			return err
		}
	}
	for _, id := range sortedKeys(t.Slots) {
		s := t.Slots[id]
		if err := validSlot(s); err != nil {
			return err
		}
		if s.Internal {
			continue
		}
		addGroup(s.Address)
		// the slot at P and the slot at P/* are the same fallback
		key := s.Address.Endpoint() + s.Address.Path
		if lastSegment(s.Address) == "*" {
			key = s.Address.Endpoint() + parentPath(s.Address)
		}
		if other, ok := fallback[key]; ok {
			return refuse(CodeSlotTaken, s.Address.String(), "same fallback as %s", t.Slots[other].Address)
		}
		fallback[key] = id
	}
	for _, id := range sortedKeys(t.Points) {
		p := t.Points[id]
		if p.ID != PointID(p.Kind, p.Address) {
			return refuse(CodeInvalid, p.Address.String(), "point id")
		}
		if p.Request != nil && (!p.Pending || p.Request.By == "" || len(p.Request.By) > 256 || p.Request.At <= 0) {
			return refuse(CodeInvalid, p.Address.String(), "request")
		}
		if p.Kind == PointPort {
			addGroup(p.Address)
			if err := validPorts(p); err != nil {
				return err
			}
		}
		if p.Routable != nil {
			if _, ok := ParseKind(p.Routable.Resolved); !ok {
				return refuse(CodeRoutableUnknown, p.Address.String(), "kind %q", p.Routable.Resolved)
			}
		}
	}
	for host, keys := range groups {
		seen := map[uint16]string{}
		for k := range keys {
			ports := DefaultPorts
			if k != "" {
				a, _ := ParseAddress(host + ":" + k)
				ports = a.Ports
			}
			for _, n := range ports {
				if prior, ok := seen[n]; ok && prior != k {
					return refuse(CodePortOverlap, fmt.Sprintf("%s:%d", host, n), "port in two groups")
				}
				seen[n] = k
			}
		}
	}
	return nil
}

func validSlot(s Slot) error {
	at := s.Address.String()
	if s.ID != SlotID(s.Address, s.Internal, s.Name) {
		return refuse(CodeInvalid, at, "slot id")
	}
	if n, err := s.Address.Normal(); err != nil || n.String() != s.Address.String() {
		return refuse(CodeInvalid, at, "address not normal")
	}
	if s.Internal && (s.Name == "" || !kindWord(s.Name)) {
		return refuse(CodeInvalid, at, "internal slot name %q", s.Name)
	}
	if !s.Internal && s.Name != "" {
		return refuse(CodeInvalid, at, "only an internal slot has a name")
	}
	seg := s.Address.Segments()
	for i, v := range seg {
		if IsPattern(v) && i != len(seg)-1 {
			return refuse(CodePatternChild, at, "a pattern is the last path segment")
		}
	}
	if hostPattern(s.Address.Host) {
		l := strings.Split(s.Address.Host, ".")
		i := 0
		for i < len(l) && IsPattern(l[i]) {
			i++
		}
		for _, x := range l[i:] {
			if IsPattern(x) {
				return refuse(CodeInvalid, at, "host patterns are the leading labels")
			}
		}
		if s.Address.Path != "/" {
			return refuse(CodePatternChild, at, "a host pattern slot takes no path")
		}
	}
	switch s.Kind {
	case SlotBalance:
		if s.Static != nil || s.Redirect != nil {
			return refuse(CodeOpNotAllowed, at, "a balance slot holds entries only")
		}
		ids := map[string]bool{}
		for _, e := range s.Entries {
			if ids[e.ID] || e.ID == "" {
				return refuse(CodeInvalid, at, "entry id %q", e.ID)
			}
			ids[e.ID] = true
			switch e.Target.Kind {
			case TargetApp, TargetStandalone, TargetRegistry, TargetClusterApp:
			default:
				return refuse(CodeInvalid, at, "target kind %q", e.Target.Kind)
			}
		}
		if s.Rotation != nil && !slices.Contains([]string{"round-robin", "weighted", "least-request", "hash", "random", "failover"}, s.Rotation.Method) {
			return refuse(CodeInvalid, at, "rotation %q", s.Rotation.Method)
		}
		if s.Recheck != 0 && (s.Recheck < RecheckMin || s.Recheck > RecheckMax) {
			return refuse(CodeInvalid, at, "recheck %ds: 10 to 300 seconds", s.Recheck)
		}
	case SlotStatic:
		if s.Static == nil || len(s.Entries) != 0 || s.Redirect != nil || s.Rotation != nil || s.Recheck != 0 {
			return refuse(CodeOpNotAllowed, at, "a static slot holds one reply")
		}
		if len(s.Static.Body) > StaticBodyMax || s.Static.Status < 100 || s.Static.Status > 599 {
			return refuse(CodeInvalid, at, "static reply")
		}
	case SlotRedirect:
		if s.Redirect == nil || s.Redirect.To == "" || len(s.Entries) != 0 || s.Static != nil || s.Rotation != nil || s.Recheck != 0 {
			return refuse(CodeOpNotAllowed, at, "a redirect slot holds one address")
		}
	default:
		return refuse(CodeInvalid, at, "slot kind %q", s.Kind)
	}
	return nil
}

func validPorts(p Point) error {
	at := p.Address.String()
	group := p.Address.Ports
	if len(group) == 0 {
		group = DefaultPorts
	}
	for _, port := range p.Ports {
		if !slices.Contains(group, port.Number) {
			return refuse(CodeInvalid, at, "port %d is not in the group", port.Number)
		}
		for _, proto := range port.Protocols {
			switch proto {
			case ProtoHTTP1, ProtoHTTP2:
			case ProtoHTTP3:
				if !port.Secured {
					return refuse(CodePortSecurity, at, "h3 needs a secured port")
				}
			default:
				return refuse(CodePortProtocol, at, "protocol %q", proto)
			}
		}
		if port.Upgrade != nil && *port.Upgrade && port.Secured {
			return refuse(CodePortSecurity, at, "a secured port does not upgrade")
		}
	}
	return nil
}

// PortSettings are the effective settings of port n in the group of a:
// the port point's own, else the defaults (443 secured in the default
// group; Upgrade nil means "on when the host has a certificate").
func (t Tree) PortSettings(a Address, n uint16) Port {
	if p, ok := t.Points[PointID(PointPort, Address{Host: a.Host, Ports: a.Ports, Path: "/"})]; ok {
		for _, port := range p.Ports {
			if port.Number == n {
				if port.Protocols == nil {
					port.Protocols = DefaultProtocols(port.Secured)
				}
				return port
			}
		}
	}
	secured := len(a.Ports) == 0 && n == 443
	return Port{Number: n, Secured: secured, Protocols: DefaultProtocols(secured)}
}
