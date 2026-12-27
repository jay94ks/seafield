// SPDX-License-Identifier: Apache-2.0

package exportbundle

import "slices"

// Kinds fix the order of the manifest and of every digest, so a kind is only
// ever appended there. The order an import runs them in is another thing: a
// kind appended later can be needed before an older one (a hosted data volume
// before the registry that sits on it, a provider account before the domain
// that names it). Needs is the one table of that: for each kind, the kinds
// that have to be adopted before it. ImportOrder is Kinds put in an order that
// keeps every line of the table, the earliest place in Kinds first.
//
// Every kind has its line, also when it needs nothing; a kind without a line,
// a line for a kind that does not exist, and a cycle are refused by the tests.
var Needs = map[string][]string{
	"nodes":   {},
	"tenants": {"nodes"},
	"quotas":  {"nodes", "tenants"},
	"storage": {"nodes", "tenants"},
	// A network's members are nodes; its DNS policy is the network's.
	"networks":    {"nodes", "tenants"},
	"network-dns": {"tenants", "networks"},
	"domains":     {"tenants"},
	// The records name a node when one picks the address.
	"dns-records": {"domains", "nodes"},
	// No reducer looks up more than the voter's own key; the domains stay
	// before the certificates because their names are the domains'.
	"certs":            {"nodes", "tenants", "domains"},
	"users":            {"tenants"},
	"user-credentials": {"users"},
	"volumes":          {"nodes", "tenants", "storage"},
	// A group's access list can grant tenants.
	"group":   {"tenants"},
	"secrets": {"tenants", "group"},
	// A hosted registry stands on its volume; its credentials are secrets.
	"registries":       {"nodes", "tenants", "volumes", "secrets"},
	"egress":           {"tenants"},
	"dns-upstreams":    {"tenants"},
	"cluster-firewall": {"tenants"},
	"backup-stores":    {"nodes", "tenants"},
	"diagnostics-read": {"users", "nodes"},
	"image-merge":      {"nodes"},
	"node-shell":       {"users", "nodes"},
	"checker-policies": {"tenants"},
	// A build policy names the nodes and the storage roots it builds on; a
	// context also the secrets it mounts.
	"image-build-policies": {"tenants", "nodes", "storage", "registries"},
	"image-build-contexts": {"tenants", "nodes", "storage", "secrets", "image-build-policies"},
	// An app names nodes, networks, secrets, volumes and approver accounts;
	// its registry and domain are not looked up by the reducer, but its image
	// and its routes need them to be served.
	"apps": {"nodes", "tenants", "users", "networks", "secrets", "volumes", "registries", "domains"},
	// LastKind needs every other kind, whatever the line says (see ImportOrder).
	"access-settings": {},
	// One name space with the apps; its network, users and entrance nodes.
	"virtual-apps": {"nodes", "tenants", "users", "networks", "apps"},
	// The holder's VPN key travels whole in the account's record.
	"vpn-addresses": {"virtual-apps", "users"},
}

// LastKind is adopted after every other kind: it carries settings that can
// hit the import that is still running (the node shell, token lifetimes) and
// the account of a volume file grant, so nothing appended later may run after it.
const LastKind = "access-settings"

// ImportOrder is the order an import adopts the kinds in.
func ImportOrder() []string {
	order, _ := orderKinds(Kinds, Needs)
	return order
}

// orderKinds puts kinds in an order where every kind follows the ones it needs;
// among the kinds that are ready, the one that comes first in kinds goes first.
// ok is false when the table has a cycle or names a kind that is not in kinds.
func orderKinds(kinds []string, needs map[string][]string) (order []string, ok bool) {
	if slices.Contains(kinds, LastKind) {
		// LastKind waits for every other kind, also one appended later.
		all := make(map[string][]string, len(needs))
		for k, v := range needs {
			all[k] = v
		}
		all[LastKind] = slices.DeleteFunc(slices.Clone(kinds), func(k string) bool { return k == LastKind })
		needs = all
	}
	done := map[string]bool{}
	for len(order) < len(kinds) {
		next := ""
		for _, k := range kinds {
			if done[k] {
				continue
			}
			ready := true
			for _, n := range needs[k] {
				if !slices.Contains(kinds, n) {
					return slices.Clone(kinds), false
				}
				if !done[n] {
					ready = false
					break
				}
			}
			if ready {
				next = k
				break
			}
		}
		if next == "" {
			return slices.Clone(kinds), false
		}
		done[next] = true
		order = append(order, next)
	}
	return order, true
}
