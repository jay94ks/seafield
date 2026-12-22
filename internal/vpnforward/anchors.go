// SPDX-License-Identifier: Apache-2.0

package vpnforward

import "github.com/jay94ks/seafield/internal/network"

// AnchorApp is one virtual app seen from the packet plane of its network: the
// owner its users' addresses belong to and the committed candidates that may
// anchor its traffic (node IDs, sorted). It is read from the committed books;
// which candidate is current is never stored.
type AnchorApp struct {
	App        [32]byte
	Owner      [32]byte
	Network    string
	Candidates []string
}

// Anchors lists the virtual apps whose network is known here, with their
// candidates, ordered by tenant and app. An app with no candidate is left out:
// nothing can anchor it.
func Anchors(cluster [32]byte, b Books, networkOf func(tenant, logical string) (string, bool)) []AnchorApp {
	var out []AnchorApp
	for _, a := range b.Apps.Apps {
		name, ok := networkOf(a.Tenant, a.Network)
		if !ok || len(a.Anchors) == 0 {
			continue
		}
		id := AppID(a.Tenant, a.App)
		out = append(out, AnchorApp{App: id, Owner: network.VirtualOwner(cluster, id), Network: name, Candidates: append([]string(nil), a.Anchors...)})
	}
	return out
}

// Current is the one rule that picks the candidate a node sends a user's
// traffic through: the first committed candidate, in the committed order, that
// this node can reach right now. self counts as reachable (a candidate node
// reaches itself), reachable says it for every other node. ok is false when
// none is. The entrance side and the plane's plan both call this function, so
// they cannot disagree about which candidate they mean.
func Current(candidates []string, self string, reachable func(node string) bool) (node string, ok bool) {
	for _, c := range candidates {
		if c == self || reachable(c) {
			return c, true
		}
	}
	return "", false
}
