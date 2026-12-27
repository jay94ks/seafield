// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/registryroute"
)

// checkRegistryPlaces checks every changed registry/forward node of a tree
// change against the registry book (devel/design/ingress-mappable-slots.md
// "registry 자리"): the registry exists in the node's own scope (the
// cluster's registry under the cluster scope, a tenant's under that
// tenant), and the node sits where docker clients reach it: the host of
// its authority, the whole path, and the authority's port secured. A later
// authority change or delete leaves the node in place with no target.
func (p Policy) checkRegistryPlaces(s state.State, t tree.Tree, changed []string) error {
	var book *Registries
	for _, id := range changed {
		pt, ok := t.Points[id]
		if !ok || pt.Routable == nil {
			continue
		}
		if k, _ := tree.ParseKind(pt.Routable.Resolved); k.Family() != registryroute.Kind.Family() {
			continue
		}
		at := pt.Address.String()
		k, _ := tree.ParseKind(pt.Routable.Kind)
		c, _, err := registryroute.Decode(pt.Routable.Config, k.Exact())
		if err != nil {
			return err
		}
		if c.Tenant == "" && pt.Owner.Kind != tree.OwnerCluster || c.Tenant != "" && (pt.Owner.Kind != tree.OwnerTenant || pt.Owner.Tenant != c.Tenant) {
			return &tree.Error{Code: tree.CodeNotOwner, At: at, Why: "a registry goes under its own tenant (the cluster's under the cluster)"}
		}
		if book == nil {
			b, err := p.Registries(s)
			if err != nil {
				return &tree.Error{Code: tree.CodeInvalid, At: at, Why: "registry book unreadable"}
			}
			book = &b
		}
		entry, ok := book.Entry(c.Tenant, c.Registry)
		if !ok || entry.Deleted {
			return &tree.Error{Code: registryroute.CodeNoRegistry, At: at, Why: "no such registry"}
		}
		host, port, err := registryAuthorityHostPort(entry.Spec.Authority)
		if err != nil {
			return &tree.Error{Code: registryroute.CodePlace, At: at, Why: "registry authority"}
		}
		group := pt.Address.Ports
		if len(group) == 0 {
			group = tree.DefaultPorts
		}
		if pt.Address.Host != host || pt.Address.Path != "" && pt.Address.Path != "/" {
			return &tree.Error{Code: registryroute.CodePlace, At: at, Why: "a registry sits at its authority's host " + host + " on the whole path"}
		}
		if !slices.Contains(group, port) || !t.PortSettings(pt.Address, port).Secured {
			return &tree.Error{Code: registryroute.CodePlace, At: at, Why: "the authority's port " + strconv.Itoa(int(port)) + " must be a secured port of the place"}
		}
	}
	return nil
}

// registryAuthorityHostPort is an authority's lower-case host and port
// (443 when none).
func registryAuthorityHostPort(authority string) (string, uint16, error) {
	u, err := url.Parse("https://" + authority)
	if err != nil || u.Hostname() == "" {
		return "", 0, ErrCatalog
	}
	port := uint16(443)
	if v := u.Port(); v != "" {
		n, err := strconv.ParseUint(v, 10, 16)
		if err != nil || n == 0 {
			return "", 0, ErrCatalog
		}
		port = uint16(n)
	}
	return strings.ToLower(u.Hostname()), port, nil
}

// registryStillNamed is why a deleted registry's name cannot be taken again
// yet: a standing setting that names it would pass to the new registry.
func (p Policy) registryStillNamed(s state.State, tenant, id string) (string, error) {
	builds, err := p.ImageBuilds(s)
	if err != nil {
		return "", err
	}
	for _, row := range builds.Policies {
		if !row.Deleted && row.Spec.Tenant == tenant && row.Spec.Registry == id {
			return "the build policy still names the deleted registry; change or delete the policy first", nil
		}
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return "", err
	}
	for _, pt := range book.Tree.Points {
		if pt.Routable == nil {
			continue
		}
		if k, _ := tree.ParseKind(pt.Routable.Resolved); k.Family() != registryroute.Kind.Family() {
			continue
		}
		k, _ := tree.ParseKind(pt.Routable.Kind)
		c, _, err := registryroute.Decode(pt.Routable.Config, k.Exact())
		if err != nil {
			return "", err
		}
		if c.Tenant == tenant && c.Registry == id {
			return "the ingress node at " + pt.Address.String() + " still names the deleted registry; remove it first", nil
		}
	}
	return "", nil
}
