// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"net"
	"strconv"
	"strings"
)

// checkAsk is the first part of a failed check's text: the service and port
// asked, when the backend's service says where it comes from, and the request.
func checkAsk(s Spec, b BackendSpec) string {
	path := b.HealthPath
	if path == "" {
		path = "/"
	}
	ask := "GET " + path
	for _, svc := range s.Services {
		for _, x := range svc.Backends {
			if x.ID == b.ID && svc.Source != nil && svc.Source.Service != "" {
				return net.JoinHostPort(svc.Source.Service, strconv.Itoa(int(svc.Source.Port))) + ": " + ask
			}
		}
	}
	return ask
}

// checkFailureText is Observation.LastHealthFailure: what was asked, what
// came back and which backend it was.
func checkFailureText(ask, reason, backend string) string {
	if code, ok := strings.CutPrefix(reason, "http-"); ok {
		ask += " answered " + code
	} else {
		ask += " failed: " + reason
	}
	return ask + " (backend " + backend + ")"
}

// CheckTarget reads the service and port back from a failed check's text. ok
// is false when the text names no service.
func CheckTarget(text string) (service string, port uint16, ok bool) {
	head, _, found := strings.Cut(text, ": GET ")
	if !found {
		return "", 0, false
	}
	host, raw, err := net.SplitHostPort(head)
	if err != nil {
		return "", 0, false
	}
	n, err := strconv.ParseUint(raw, 10, 16)
	if err != nil {
		return "", 0, false
	}
	return host, uint16(n), true
}
