// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"gopkg.in/yaml.v3"
)

// The yaml form of x-sfc.ingress is a list of routes
// (devel/design/yaml-formats.md 3.1). Listeners and the request/connection
// limits are not in the file: the listeners are the route gateway's shared
// listeners on the route's node (GatewayListeners, filled when planning) and
// the limits are DefaultIngressRuntime (RaisedIngressRuntime of it under
// app-ingress-defaults), lowered to the tenant's ingress limit. The Go
// fields and their JSON stay as they are.

// DefaultIngressRuntime is the limit set of every ingress declared in a file
// before the raised starting limits (RaisedIngressRuntime) and the tenant's
// limit apply.
var DefaultIngressRuntime = IngressRuntime{
	MaxRequests:             64,
	MaxConnections:          256,
	MaxHeaderBytes:          16 << 10,
	MaxBodyBytes:            8 << 20,
	BufferBytes:             64 * (64 << 10), // ingress needs 64KiB of buffer per request
	RequestTimeoutMS:        int(30 * time.Second / time.Millisecond),
	DialTimeoutMS:           int(2 * time.Second / time.Millisecond),
	ResponseHeaderTimeoutMS: int(10 * time.Second / time.Millisecond),
	HealthIntervalMS:        int(time.Second / time.Millisecond),
}

// The raised starting limits of an ingress under app-ingress-defaults.
const (
	RaisedMaxRequests    = 256
	RaisedMaxConnections = 1024
)

// RaisedIngressRuntime is r with the starting limits raised; the tenant's
// ingress limit lowers it afterwards (LowerIngressRuntime). The buffer
// grows with the requests (64KiB each).
func RaisedIngressRuntime(r IngressRuntime) IngressRuntime {
	r.MaxRequests = max(r.MaxRequests, RaisedMaxRequests)
	r.MaxConnections = max(r.MaxConnections, RaisedMaxConnections)
	r.BufferBytes = max(r.BufferBytes, r.MaxRequests*(64<<10))
	return r
}

// ingressRouteYAML is one line of x-sfc.ingress: an address, its target
// and the settings of that slot. Secured, protocols, upgrade, error rules
// and Routable kinds are not app.yaml keys: ports and hosts are shared by
// every app of the host, so they change only through the tree (sfcli
// ingress, sfc-web). Unknown keys (the old id and prefix included) are
// INVALID_FIELD.
type ingressRouteYAML struct {
	Host    string   `yaml:"host,omitempty"`
	Path    string   `yaml:"path,omitempty"`
	Ports   []uint16 `yaml:"ports,omitempty,flow"`
	Aliases []string `yaml:"aliases,omitempty,flow"`
	Service string   `yaml:"service,omitempty"`
	Port    uint16   `yaml:"port,omitempty"`
	Network string   `yaml:"network,omitempty"`
	Health  string   `yaml:"health,omitempty"`
	Node    string   `yaml:"node,omitempty"`
	Gateway string   `yaml:"gateway,omitempty"`
	// Weight is a pointer only here, so `weight: 0` is refused rather
	// than read as no weight; the stored line keeps uint32.
	Weight  *uint32            `yaml:"weight,omitempty"`
	Balance *ingress.Balance   `yaml:"balance,omitempty"`
	Limits  *routeLimitsYAML   `yaml:"limits,omitempty"`
	Errors  []IngressErrorRule `yaml:"errors,omitempty"`
}

// routeLimitsYAML is a line's `limits` block (yaml-formats.md 3.1): a key
// not written takes its default.
type routeLimitsYAML struct {
	Timeout  string `yaml:"timeout,omitempty"`
	Idle     string `yaml:"idle,omitempty"`
	Response string `yaml:"response,omitempty"`
	Body     string `yaml:"body,omitempty"`
	Requests int    `yaml:"requests,omitempty"`
}

// DefaultRouteLimits are the limits of a key a `limits` block leaves out.
var DefaultRouteLimits = ingress.RouteLimits{TimeoutMS: 30_000, IdleMS: 60_000, ResponseMS: 10_000, BodyBytes: 8 << 20, Requests: 64}

func (l routeLimitsYAML) limits() (*ingress.RouteLimits, error) {
	out := DefaultRouteLimits
	for _, d := range []struct {
		text string
		ms   *int64
	}{{l.Timeout, &out.TimeoutMS}, {l.Idle, &out.IdleMS}, {l.Response, &out.ResponseMS}} {
		if d.text == "" {
			continue
		}
		v, err := time.ParseDuration(d.text)
		if err != nil || v <= 0 || v%time.Millisecond != 0 {
			return nil, inputError("INVALID_FIELD", "x-sfc.ingress.limits")
		}
		*d.ms = v.Milliseconds()
	}
	if l.Body != "" {
		b, err := byteSize(l.Body)
		if err != nil || b == 0 || b > ingress.MaxRouteBodyBytes {
			return nil, inputError("INVALID_FIELD", "x-sfc.ingress.limits")
		}
		out.BodyBytes = int64(b)
	}
	if l.Requests != 0 {
		out.Requests, out.RequestsGiven = l.Requests, true
	}
	// The tenant ingress limit is checked when planning; here only the
	// ingress caps.
	if out.Validate(math.MaxInt32) != nil {
		return nil, inputError("INVALID_FIELD", "x-sfc.ingress.limits")
	}
	return &out, nil
}

func routeLimitsOf(l *ingress.RouteLimits) *routeLimitsYAML {
	if l == nil {
		return nil
	}
	ms := func(v int64) string { return (time.Duration(v) * time.Millisecond).String() }
	body, _ := VolumeSize(l.BodyBytes).MarshalYAML()
	// The default is left out unless the file wrote it, so that reading the
	// text again does not take it as written.
	requests := l.Requests
	if !l.RequestsWritten && !l.RequestsGiven && requests == DefaultRouteLimits.Requests {
		requests = 0
	}
	return &routeLimitsYAML{Timeout: ms(l.TimeoutMS), Idle: ms(l.IdleMS), Response: ms(l.ResponseMS), Body: fmt.Sprint(body), Requests: requests}
}

// Address is the line's slot address in canonical form (tree.Address
// rules: host lower case, ports sorted with the default :80 + :443 as
// none, path clean, `/` when empty).
func (r IngressRouteDeclaration) Address() (tree.Address, error) {
	return tree.Address{Host: r.Host, Ports: r.Ports, Path: r.Path}.Normal()
}

func (i *IngressDeclaration) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 || len(n.Content) > 256 {
		return inputError("INVALID_INGRESS", "x-sfc.ingress")
	}
	var lines []ingressRouteYAML
	if err := strictNode(n, &lines); err != nil {
		return err
	}
	// Node is the first line's server: the app's first listener step
	// (IngressStepID "http") runs there; each line keeps its own.
	out := IngressDeclaration{Node: lines[0].Node, Runtime: DefaultIngressRuntime, Routes: []IngressRouteDeclaration{}}
	aliases := map[string][]string{}
	slots := map[string]IngressRouteDeclaration{}
	given := map[string]bool{}
	reached := map[[3]string]bool{}
	for _, l := range lines {
		// Each line is served on its own server (IngressByNode); a line
		// without one is on the first line's.
		gateway := l.Gateway
		switch gateway {
		case "":
			gateway = "external"
		case "external", "local", GatewayNone:
		default:
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress")
		}
		var weight uint32
		if l.Weight != nil {
			if *l.Weight == 0 {
				return IngressWeightRefusal(IngressWeightZero)
			}
			weight = *l.Weight
		}
		r := IngressRouteDeclaration{Host: l.Host, Path: l.Path, Ports: l.Ports, Aliases: l.Aliases, Service: l.Service, Network: l.Network, Port: l.Port, HealthPath: l.Health,
			Node: l.Node, Gateway: gateway, Weight: weight, Balance: l.Balance, Errors: l.Errors}
		if l.Limits != nil {
			limits, err := l.Limits.limits()
			if err != nil {
				return err
			}
			r.Limits = limits
		}
		if gateway == GatewayNone {
			if key := l.addressKey(); key != "" {
				return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress "+key+" with gateway: none")
			}
			if !identifier(l.Node) {
				return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress node with gateway: none")
			}
			if reached[[3]string{l.Node, l.Service, strconv.Itoa(int(l.Port))}] {
				return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress duplicate gateway: none line")
			}
			reached[[3]string{l.Node, l.Service, strconv.Itoa(int(l.Port))}] = true
			out.Routes = append(out.Routes, r)
			continue
		}
		addr, err := r.Address()
		if err != nil {
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress")
		}
		// The stored line is canonical: lower-case host, clean path, ports
		// sorted with the default group as none.
		r.Host, r.Ports, r.Path = addr.Host, addr.Ports, addr.Path
		if len(r.Aliases) == 0 {
			r.Aliases = nil
		}
		if l.Node != "" && !identifier(l.Node) {
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress")
		}
		for _, a := range l.Aliases {
			if !identifier(a) {
				return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress")
			}
		}
		// Aliases belong to the host: the lines of a host that write them
		// write the same set (a line may leave them out).
		if len(l.Aliases) != 0 {
			set := slices.Compact(slices.Sorted(slices.Values(l.Aliases)))
			if prev, ok := aliases[addr.Host]; ok && !slices.Equal(prev, set) {
				return inputError("INGRESS_HOST_CONFLICT", "x-sfc.ingress")
			}
			aliases[addr.Host] = set
		}
		// Two lines at one address are two entries of one slot: the slot's
		// balance and limits must agree.
		key := addr.String()
		if prev, ok := slots[key]; ok && (!reflect.DeepEqual(prev.Balance, r.Balance) || !sameLimits(prev.Limits, r.Limits) || !reflect.DeepEqual(prev.Errors, r.Errors)) {
			return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress")
		}
		slots[key] = r
		if r.Limits != nil && r.Limits.RequestsGiven {
			given[key] = true
		}
		out.Routes = append(out.Routes, r)
	}
	// The lines of one address are one slot: `requests` that one of them
	// writes is written for the slot.
	for _, r := range out.Routes {
		if r.Gateway == GatewayNone || r.Limits == nil {
			continue
		}
		if address, err := r.Address(); err == nil && given[address.String()] {
			r.Limits.RequestsGiven = true
		}
	}
	*i = out
	return nil
}

// sameLimits reports whether two lines have the same limits, whether or not
// each of them writes `requests`.
func sameLimits(a, b *ingress.RouteLimits) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.RequestsGiven, y.RequestsGiven = false, false
	return x == y
}

func (i IngressDeclaration) MarshalYAML() (any, error) {
	lines := []ingressRouteYAML{}
	declared := i.Routes
	if len(declared) == 0 {
		declared = IngressRoutes(i) // the older single-host form
	}
	for _, r := range declared {
		var weight *uint32
		if r.Weight != 0 {
			weight = &r.Weight
		}
		path := r.Path
		if path == "/" {
			path = ""
		}
		lines = append(lines, ingressRouteYAML{Host: r.Host, Path: path, Ports: r.Ports, Aliases: r.Aliases, Service: r.Service, Port: r.Port, Network: r.Network, Health: r.HealthPath,
			Node: r.Node, Gateway: r.Gateway, Weight: weight, Balance: r.Balance, Limits: routeLimitsOf(r.Limits), Errors: r.Errors})
	}
	return lines, nil
}

// GatewayNone is a line that opens no address: it keeps a service reachable
// for the ingress of its node, as the target of a maintenance record.
const GatewayNone = "none"

// addressKey names a key of l that only a line with an address takes.
func (l ingressRouteYAML) addressKey() string {
	switch {
	case l.Host != "":
		return "host"
	case l.Path != "":
		return "path"
	case len(l.Ports) != 0:
		return "ports"
	case len(l.Aliases) != 0:
		return "aliases"
	case l.Weight != nil:
		return "weight"
	case l.Balance != nil:
		return "balance"
	case l.Limits != nil:
		return "limits"
	}
	return ""
}

// ingressGateways lists the gateways the routes use ("both" is both).
func ingressGateways(i IngressDeclaration) (external, local bool) {
	for _, r := range IngressRoutes(i) {
		switch r.Gateway {
		case GatewayNone:
		case "external":
			external = true
		case "both":
			external, local = true, true
		default:
			local = true
		}
	}
	return external, local
}

// GatewayListeners fills an ingress declared without listeners with the
// shared listeners of the gateways its routes use on its node. A
// declaration that names its own listeners is kept as it is.
func GatewayListeners(i IngressDeclaration, gateways ingress.GatewayConfiguration) (IngressDeclaration, error) {
	if len(i.Listeners) != 0 {
		return i, nil
	}
	external, local := ingressGateways(i)
	var listeners []ListenerDeclaration
	for _, g := range []struct {
		used    bool
		gateway ingress.Gateway
	}{{external, gateways.External}, {local, gateways.Local}} {
		if !g.used {
			continue
		}
		if !g.gateway.Enabled || len(g.gateway.Listeners) == 0 {
			return i, inputError("INGRESS_GATEWAY_REQUIRED", i.Node)
		}
		for _, l := range g.gateway.Listeners {
			listeners = append(listeners, ListenerDeclaration{Shared: l.ID})
		}
	}
	if len(listeners) > 16 {
		return i, inputError("INVALID_INGRESS", "x-sfc.ingress")
	}
	i.Listeners = listeners
	return i, nil
}

// LowerIngressRuntime lowers each limit to the given ceiling (0 keeps it).
func LowerIngressRuntime(r IngressRuntime, requests, connections, buffer int) IngressRuntime {
	if requests > 0 {
		r.MaxRequests = min(r.MaxRequests, requests)
	}
	if connections > 0 {
		r.MaxConnections = min(r.MaxConnections, connections)
	}
	if buffer > 0 {
		r.BufferBytes = min(r.BufferBytes, buffer)
	}
	// Each request in flight holds 64KiB of the buffer.
	r.MaxRequests = max(1, min(r.MaxRequests, r.BufferBytes/(64<<10)))
	return r
}

// requestsOverLimit names the first line that writes more `requests` than the
// ingress serves at once, and which limit that is.
func requestsOverLimit(routes []IngressRouteDeclaration, bound int, tenant IngressRuntime) *InputError {
	for _, r := range routes {
		if r.Limits == nil || !r.Limits.RequestsWritten || r.Limits.Requests <= bound {
			continue
		}
		which := "the ingress instance's limit"
		switch {
		case tenant.MaxRequests > 0 && bound == tenant.MaxRequests:
			which = "this tenant's ingress request limit"
		case tenant.BufferBytes > 0 && bound == max(1, tenant.BufferBytes/(64<<10)):
			which = fmt.Sprintf("this tenant's ingress buffer of %d bytes, 64 KiB a request", tenant.BufferBytes)
		}
		return &InputError{"INGRESS_LIMIT_EXCEEDED", fmt.Sprintf("%s%s: requests %d, limit %d (%s)", r.Host, r.Path, r.Limits.Requests, bound, which)}
	}
	return nil
}

// RequestsOverLimit is the refusal of a new deploy of this file, or nil.
func (b Blueprint) RequestsOverLimit() error {
	if b.d.requestsOver == nil {
		return nil
	}
	return b.d.requestsOver
}
