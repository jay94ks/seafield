// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// IngressErrorRule is one rule of a line's `errors`: the requests of the
// line that fail as Match says are answered by exactly one of Static, the
// app's own Service and Port, or To (app/NAME/SERVICE:PORT of the same
// tenant, or @seafield).
type IngressErrorRule struct {
	Match   []string            `yaml:"match,flow"`
	Static  *IngressErrorAnswer `yaml:"static,omitempty" json:",omitempty"`
	Service string              `yaml:"service,omitempty" json:",omitempty"`
	Port    uint16              `yaml:"port,omitempty" json:",omitempty"`
	To      string              `yaml:"to,omitempty" json:",omitempty"`
}

// IngressErrorAnswer is a fixed reply.
type IngressErrorAnswer struct {
	Status      int    `yaml:"status"`
	ContentType string `yaml:"contentType,omitempty" json:",omitempty"`
	Body        string `yaml:"body,omitempty" json:",omitempty"`
}

// ingressErrorBodies bounds the static bodies of one app, together.
const ingressErrorBodies = 256 << 10

// validIngressErrorMatch reports an ingress failure name, a status, Nxx or
// a status range.
func validIngressErrorMatch(m string) bool {
	switch m {
	case "upstream-dial", "timeout", "no-target", "disabled", "limit":
		return true
	}
	if len(m) == 3 && strings.HasSuffix(m, "xx") {
		return m[0] == '4' || m[0] == '5'
	}
	status := func(s string) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= 400 && n <= 599
	}
	if lo, hi, ok := strings.Cut(m, "-"); ok {
		a, ok1 := status(lo)
		b, ok2 := status(hi)
		return ok1 && ok2 && a <= b
	}
	_, ok := status(m)
	return ok
}

// errorTargetOf is the app, Service and port of a rule's To.
func errorTargetOf(to string) (app, service string, port uint16, ok bool) {
	rest, ok := strings.CutPrefix(to, "app/")
	if !ok {
		return "", "", 0, false
	}
	app, rest, ok = strings.Cut(rest, "/")
	if !ok {
		return "", "", 0, false
	}
	service, number, ok := strings.Cut(rest, ":")
	n, err := strconv.ParseUint(number, 10, 16)
	return app, service, uint16(n), ok && err == nil && n != 0 && identifier(app) && identifier(service)
}

// validateIngressErrors checks the `errors` of the lines of i.
func validateIngressErrors(c Compose, i IngressDeclaration) error {
	bodies := map[string]int{}
	for _, r := range i.Routes {
		if len(r.Errors) > 0 && r.Gateway == GatewayNone {
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors: a line with gateway none takes no errors")
		}
		if len(r.Errors) > 16 {
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors")
		}
		size := 0
		for _, e := range r.Errors {
			kinds := 0
			if e.Static != nil {
				kinds++
				size += len(e.Static.Body)
				if e.Static.Status < 200 || e.Static.Status > 599 || len(e.Static.Body) > tree.StaticBodyMax {
					return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors.static")
				}
			}
			if e.Service != "" || e.Port != 0 {
				kinds++
				if _, ok := c.Services[e.Service]; !ok || e.Port == 0 {
					return inputError("MISSING_BACKEND", e.Service)
				}
			}
			if e.To != "" {
				kinds++
				if _, _, _, ok := errorTargetOf(e.To); !ok && e.To != tree.ErrorTargetSeafield {
					return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors.to")
				}
			}
			if kinds != 1 || len(e.Match) == 0 || len(e.Match) > 16 {
				return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors")
			}
			for _, m := range e.Match {
				if !validIngressErrorMatch(m) {
					return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress.errors.match "+m)
				}
			}
		}
		// Two lines at one address are one slot with one set of rules.
		bodies[r.Host+"\x00"+r.Path+"\x00"+fmt.Sprint(r.Ports)] = size
	}
	total := 0
	for _, n := range bodies {
		total += n
	}
	if total > ingressErrorBodies {
		return inputError("INGRESS_ERRORS_TOO_LARGE", "x-sfc.ingress.errors: the static bodies of one app hold at most 256 KiB")
	}
	return nil
}

// IngressErrorRules are the `errors` of the app's settled ingress lines,
// keyed by the tree slot each line's address has.
func (a Inventory) IngressErrorRules() (map[string][]ingress.FileRule, error) {
	decls, err := a.settledIngress()
	if err != nil {
		return nil, err
	}
	out := map[string][]ingress.FileRule{}
	for _, d := range decls {
		for _, r := range d.Routes {
			if len(r.Errors) == 0 {
				continue
			}
			address, err := ingressAutoAddress(r)
			if err != nil {
				return nil, err
			}
			rules := make([]ingress.FileRule, 0, len(r.Errors))
			for _, e := range r.Errors {
				rule := ingress.FileRule{Match: e.Match}
				switch {
				case e.Static != nil:
					rule.Static = &tree.Static{Status: e.Static.Status, ContentType: e.Static.ContentType, Body: []byte(e.Static.Body)}
				case e.To == tree.ErrorTargetSeafield:
					rule.Seafield = true
				case e.To != "":
					app, service, port, ok := errorTargetOf(e.To)
					if !ok {
						return nil, ErrInputs
					}
					rule.Target = &tree.Target{Kind: tree.TargetApp, Tenant: a.d.Tenant, Name: app, Service: service, Port: port}
				default:
					rule.Target = &tree.Target{Kind: tree.TargetApp, Tenant: a.d.Tenant, Name: a.d.App, Service: e.Service, Port: e.Port}
				}
				rules = append(rules, rule)
			}
			out[tree.SlotID(address, false, "")] = rules
		}
	}
	return out, nil
}

// ErrorRuleView is one `errors` rule of a settled ingress line, as shown.
type ErrorRuleView struct {
	Address string
	Match   []string
	To      string
	// Missing: no settled ingress line of the named app has the target.
	Missing bool `json:",omitempty"`

	TargetApp, TargetService string `json:"-"`
	TargetPort               uint16 `json:"-"`
}

// ErrorRuleViews are the `errors` rules of the app's settled lines, in file
// order. Missing is for the caller to fill.
func (a Inventory) ErrorRuleViews() ([]ErrorRuleView, error) {
	decls, err := a.settledIngress()
	if err != nil {
		return nil, err
	}
	var out []ErrorRuleView
	for _, d := range decls {
		for _, r := range d.Routes {
			if len(r.Errors) == 0 {
				continue
			}
			address, err := ingressAutoAddress(r)
			if err != nil {
				return nil, err
			}
			for _, e := range r.Errors {
				v := ErrorRuleView{Address: address.String(), Match: e.Match}
				switch {
				case e.Static != nil:
					v.To = fmt.Sprintf("static %d", e.Static.Status)
				case e.To == tree.ErrorTargetSeafield:
					v.To = e.To
				case e.To != "":
					app, service, port, ok := errorTargetOf(e.To)
					if !ok {
						return nil, ErrInputs
					}
					v.TargetApp, v.TargetService, v.TargetPort = app, service, port
				default:
					v.TargetApp, v.TargetService, v.TargetPort = a.d.App, e.Service, e.Port
				}
				if v.TargetApp != "" {
					v.To = fmt.Sprintf("app/%s/%s:%d", v.TargetApp, v.TargetService, v.TargetPort)
				}
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// HasIngressTarget reports whether a settled ingress line of the app sends to
// service at port.
func (a Inventory) HasIngressTarget(service string, port uint16) bool {
	decls, err := a.settledIngress()
	if err != nil {
		return false
	}
	for _, d := range decls {
		for _, r := range IngressRoutes(d) {
			if r.Service == service && r.Port == port {
				return true
			}
		}
	}
	return false
}
