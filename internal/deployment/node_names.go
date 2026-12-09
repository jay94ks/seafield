// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
)

// resolveNodes is c with every server it names by name given by id
// (names maps a live server's name to its id). A reference that is
// already an id, or names no live server, stays as it is and planning
// answers for it. c's maps and slices are copied, never changed.
func (c Compose) resolveNodes(names map[string]string) Compose {
	if len(names) == 0 {
		return c
	}
	return c.mapNodes(func(ref string) string {
		if v, ok := names[ref]; ok {
			return v
		}
		return ref
	})
}

// usedNodeNames is the part of names that c uses: the names c gives
// servers by, each with the id compile read. A blueprint keeps it so the
// person's own app.yaml, which names servers, still matches the ids the
// plan froze (matchesBlueprintInput) without the live table.
func (c Compose) usedNodeNames(names map[string]string) map[string]string {
	var used map[string]string
	c.mapNodes(func(ref string) string {
		if v, ok := names[ref]; ok && v != ref {
			if used == nil {
				used = map[string]string{}
			}
			used[ref] = v
		}
		return ref
	})
	return used
}

// validFrozenNodeNames: each entry maps a server name (never an id) to
// a server id.
func validFrozenNodeNames(names map[string]string) bool {
	for name, id := range names {
		if nodeid.Text(name) || !identifier(name) || !identifier(id) || name == id {
			return false
		}
	}
	return true
}

// mapNodes is c with id applied to every server reference. c's maps and
// slices are copied, never changed.
func (c Compose) mapNodes(id func(string) string) Compose {
	if len(c.Services) > 0 {
		services := maps.Clone(c.Services)
		for k, s := range services {
			s.Sfc.Node = id(s.Sfc.Node)
			if len(s.Sfc.Nodes) > 0 {
				s.Sfc.Nodes = slices.Clone(s.Sfc.Nodes)
				for i := range s.Sfc.Nodes {
					s.Sfc.Nodes[i] = id(s.Sfc.Nodes[i])
				}
			}
			services[k] = s
		}
		c.Services = services
	}
	if len(c.Volumes) > 0 {
		vols := maps.Clone(c.Volumes)
		for k, v := range vols {
			v.Sfc.Node = id(v.Sfc.Node)
			vols[k] = v
		}
		c.Volumes = vols
	}
	if in := c.Sfc.Ingress; in != nil {
		copied := *in
		copied.Node = id(copied.Node)
		if len(copied.Routes) > 0 {
			copied.Routes = slices.Clone(copied.Routes)
			for i := range copied.Routes {
				copied.Routes[i].Node = id(copied.Routes[i].Node)
			}
		}
		c.Sfc.Ingress = &copied
	}
	if len(c.Sfc.Registries) > 0 {
		regs := maps.Clone(c.Sfc.Registries)
		for k, r := range regs {
			r.Node = id(r.Node)
			regs[k] = r
		}
		c.Sfc.Registries = regs
	}
	return c
}

// keepOriginal is current, recompiled from b's input (which holds ids), with
// b's original document and the names that document gives servers: the
// recompile reads no names, so without them the document no longer matches
// (E4 rerun 2026-12-08: an app.yaml naming its server was refused at accept,
// "the record changed").
func (b Blueprint) keepOriginal(current Blueprint) Blueprint {
	current.d.Document = b.OriginalDocument()
	current.d.NodeNames = maps.Clone(b.d.NodeNames)
	return current
}
