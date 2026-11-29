// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
)

// acme/challenge:v1 answers the reserved ACME HTTP-01 place
// (ACMEPath, made by acme-reserve). It hands every GET or HEAD for a token
// to the cluster's ACME responder (certstore Catalog.ACMEResponder, the web
// app's -acme-advertise address) with Host and path unchanged, so any
// ingress node that the CA reaches gives the same answer: tokens live only
// in the responder, never in the tree or on the nodes. Anything else, or
// no responder set, is 404. The reserved place answers ahead of a port's
// upgrade redirect, a switched-off host and error rules (the executor's
// order), so renewals keep working during maintenance.

// acmeResponder is the responder address this node uses. The ingress
// runtime sets it from the certificate store it reconciles; Compile never
// reads it (it must stay deterministic), only Handle does.
var acmeResponder atomic.Pointer[netip.AddrPort]

// SetACMEResponder sets the node's responder address; an invalid or zero
// address clears it.
func SetACMEResponder(a netip.AddrPort) {
	if !a.IsValid() || a.Port() == 0 {
		acmeResponder.Store(nil)
		return
	}
	acmeResponder.Store(&a)
}

func currentACMEResponder() (netip.AddrPort, bool) {
	p := acmeResponder.Load()
	if p == nil {
		return netip.AddrPort{}, false
	}
	return *p, true
}

type acmeChallenge struct{}

func (acmeChallenge) Kind() Kind { return KindACME }

// Compile takes no config and no children (the place is reserved: nothing
// may be added below it).
func (acmeChallenge) Compile(config json.RawMessage, children []ChildRef, exact bool) (Handler, []string, error) {
	var warnings []string
	if len(config) != 0 && string(config) != "{}" && string(config) != "null" {
		if exact {
			return nil, nil, refuse(CodeConfigUnknown, KindACME.String(), "takes no config")
		}
		warnings = append(warnings, KindACME.String()+" takes no config: ignored")
	}
	if len(children) > 0 {
		return nil, nil, refuse(CodeMappableReserved, ACMEPath, "nothing may be added below the ACME place")
	}
	return acmeHandler{}, warnings, nil
}

type acmeHandler struct{}

// Handle forwards GET/HEAD /.well-known/acme-challenge/<token> to the
// responder with the request's Host and whole path (KeepPath): the
// responder checks both.
func (acmeHandler) Handle(r *Request) (Action, error) {
	token := strings.TrimPrefix(r.Rest, "/")
	if r.HTTP.Method != http.MethodGet && r.HTTP.Method != http.MethodHead || token == "" || strings.Contains(token, "/") {
		return notFound{}, nil
	}
	a, ok := currentACMEResponder()
	if !ok {
		return notFound{}, nil
	}
	return ToBackend{Address: a.Addr().String(), Port: a.Port(), ForwardedFor: true, KeepPath: true}, nil
}

// notFound answers 404 at the node itself.
type notFound struct{}

func (notFound) Execute(x Exchange) error {
	http.NotFound(x.Writer(), x.Request())
	return nil
}

func init() { Register(acmeChallenge{}) }
