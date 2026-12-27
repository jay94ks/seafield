// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// errExitDenied marks a probe of an exit check about a service the ended Task
// may not ask about. The text says why.
var errExitDenied = errors.New("denied")

// exitNameShown bounds how much of a refused name a refusal repeats: the name
// is the script's own text.
const exitNameShown = 64

// exitName is the app and service a probe asks about, both in the form of
// cluster names. A name is only taken in the cluster form "service.app", with
// anything after it.
func exitName(own, app, service, name string) (string, string, error) {
	if name != "" {
		labels := strings.Split(strings.TrimSuffix(name, "."), ".")
		if app != "" || service != "" || len(labels) < 2 || labels[0] == "" || labels[1] == "" {
			return "", "", fmt.Errorf("%w: %q is not a cluster name of a service", errExitDenied, cutText(name, exitNameShown))
		}
		app, service = labels[1], labels[0]
	}
	if app == "" {
		app = own
	}
	if !lifecycle.ValidName(app) || !lifecycle.ValidName(service) {
		return "", "", fmt.Errorf("%w: %q of app %q is not a cluster name of a service", errExitDenied, cutText(service, exitNameShown), cutText(app, exitNameShown))
	}
	return app, service, nil
}

// exitShared is the networks both the ended Task and a Task of the target
// service use: the bridge on the ended Task's server and the name the target
// has there.
type exitShared struct{ Bridge, Name string }

func exitSharedNetworks(ended map[string]string, targets []map[string]string, app, service string) ([]exitShared, error) {
	var out []exitShared
	for logical, bridge := range ended {
		if !slices.ContainsFunc(targets, func(t map[string]string) bool { _, ok := t[logical]; return ok }) {
			continue
		}
		// An app's own network names its services alone; a network apps share
		// names them "service.app".
		name := service + "." + app
		if parts := strings.Split(logical, "/"); strings.HasPrefix(logical, "network/bridge/") && len(parts) == 5 && parts[3] == app {
			name = service
		}
		out = append(out, exitShared{bridge, name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no network of the ended container is used by %s of app %s", errExitDenied, service, app)
	}
	slices.SortFunc(out, func(a, b exitShared) int { return strings.Compare(a.Bridge, b.Bridge) })
	return out, nil
}

// exitResolve answers found if the DNS of one shared network has the name, and
// fails only when none of them can say.
func exitResolve(shared []exitShared, look func(bridge, name string) (bool, error)) (contract.ResolveResult, error) {
	var failed error
	answered := false
	for _, network := range shared {
		found, err := look(network.Bridge, network.Name)
		if err != nil {
			failed = err
			continue
		}
		if found {
			return contract.ResolveResult{Found: true}, nil
		}
		answered = true
	}
	if !answered {
		return contract.ResolveResult{}, failed
	}
	return contract.ResolveResult{}, nil
}

// cutText is s as valid UTF-8 of at most limit bytes, cut between characters.
func cutText(s string, limit int) string {
	s = strings.ToValidUTF8(s, "?")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
