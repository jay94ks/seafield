// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"strconv"

	"gopkg.in/yaml.v3"
)

// IngressRouteInput is one x-sfc.ingress route as a delta carries it: the
// same fields as the file's route (ingressRouteYAML), by their Go names.
type IngressRouteInput ingressRouteYAML

// IngressRouteDelta changes the routes of a stored document without sending
// the document: Add appends routes, Update replaces the route with the same
// ID, Remove drops routes by ID. Every route an Add or Update names carries
// an explicit ID; unnamed routes of the document get their place name
// (route-N) written into it first, so a removal never renames another route.
type IngressRouteDelta struct {
	Add    []IngressRouteInput `json:",omitempty"`
	Update []IngressRouteInput `json:",omitempty"`
	Remove []string            `json:",omitempty"`
}

// Empty reports whether d changes nothing.
func (d IngressRouteDelta) Empty() bool {
	return len(d.Add) == 0 && len(d.Update) == 0 && len(d.Remove) == 0
}

// ApplyIngressDelta returns doc with d applied to its x-sfc.ingress list and
// every other node kept as written. A list left empty removes the key. The
// result is still checked by the ordinary parser and compiler.
func ApplyIngressDelta(doc []byte, d IngressRouteDelta) ([]byte, error) {
	const path = "x-sfc.ingress"
	if d.Empty() || len(d.Add)+len(d.Update)+len(d.Remove) > 256 {
		return nil, inputError("INVALID_INGRESS_DELTA", path)
	}
	named := map[string]bool{}
	for _, list := range [][]IngressRouteInput{d.Add, d.Update} {
		for _, r := range list {
			if !identifier(r.ID) || named[r.ID] {
				return nil, inputError("INVALID_INGRESS_DELTA", path)
			}
			named[r.ID] = true
		}
	}
	for _, id := range d.Remove {
		if !identifier(id) || named[id] {
			return nil, inputError("INVALID_INGRESS_DELTA", path)
		}
		named[id] = true
	}
	var tree yaml.Node
	if err := yaml.Unmarshal(doc, &tree); err != nil || tree.Kind != yaml.DocumentNode || len(tree.Content) != 1 || tree.Content[0].Kind != yaml.MappingNode {
		return nil, inputError("INVALID_INGRESS_DELTA", "document")
	}
	root := tree.Content[0]
	sfc := mappingValue(root, "x-sfc")
	if sfc == nil {
		sfc = &yaml.Node{Kind: yaml.MappingNode}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "x-sfc"}, sfc)
	} else if sfc.Kind != yaml.MappingNode {
		return nil, inputError("INVALID_INGRESS_DELTA", "x-sfc")
	}
	list := mappingValue(sfc, "ingress")
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode}
		sfc.Content = append(sfc.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "ingress"}, list)
	} else if list.Kind != yaml.SequenceNode {
		return nil, inputError("INVALID_INGRESS_DELTA", path)
	}
	// Name every unnamed route by its place before anything moves.
	at := map[string]int{}
	for i, item := range list.Content {
		if item.Kind != yaml.MappingNode {
			return nil, inputError("INVALID_INGRESS_DELTA", path)
		}
		id := mappingValue(item, "id")
		if id == nil {
			id = &yaml.Node{Kind: yaml.ScalarNode, Value: "route-" + strconv.Itoa(i+1)}
			item.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Value: "id"}, id}, item.Content...)
		}
		if id.Kind != yaml.ScalarNode || at[id.Value] != 0 {
			return nil, inputError("INVALID_INGRESS_DELTA", path)
		}
		at[id.Value] = i + 1
	}
	encode := func(r IngressRouteInput) (*yaml.Node, error) {
		var n yaml.Node
		if err := n.Encode(ingressRouteYAML(r)); err != nil {
			return nil, inputError("INVALID_INGRESS_ROUTE", path+"."+r.ID)
		}
		n.Style = yaml.FlowStyle
		return &n, nil
	}
	for _, r := range d.Update {
		i := at[r.ID]
		if i == 0 {
			return nil, inputError("INGRESS_ROUTE_UNKNOWN", path+"."+r.ID)
		}
		n, err := encode(r)
		if err != nil {
			return nil, err
		}
		list.Content[i-1] = n
	}
	removed := map[int]bool{}
	for _, id := range d.Remove {
		i := at[id]
		if i == 0 {
			return nil, inputError("INGRESS_ROUTE_UNKNOWN", path+"."+id)
		}
		removed[i-1] = true
	}
	kept := list.Content[:0]
	for i, item := range list.Content {
		if !removed[i] {
			kept = append(kept, item)
		}
	}
	list.Content = kept
	for _, r := range d.Add {
		if at[r.ID] != 0 {
			return nil, inputError("INGRESS_ROUTE_EXISTS", path+"."+r.ID)
		}
		n, err := encode(r)
		if err != nil {
			return nil, err
		}
		list.Content = append(list.Content, n)
	}
	if len(list.Content) == 0 {
		dropMappingKey(sfc, "ingress")
		if len(sfc.Content) == 0 {
			dropMappingKey(root, "x-sfc")
		}
	}
	var out bytes.Buffer
	e := yaml.NewEncoder(&out)
	e.SetIndent(2)
	if err := e.Encode(&tree); err != nil || e.Close() != nil {
		return nil, inputError("INVALID_INGRESS_DELTA", "document")
	}
	return out.Bytes(), nil
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func dropMappingKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// OnlyIngressDiffers reports whether next plans every step but its ingress
// exactly as accepted does (goal, dependencies, identity and activation),
// and otherwise the first step that differs. It does not depend on what has
// run yet, so it holds for an accepted plan whose Tasks have not started.
func OnlyIngressDiffers(accepted, next Blueprint) (string, bool) {
	before := map[string]Step{}
	for _, s := range accepted.Steps() {
		if s.Kind != "ingress" {
			before[s.Key] = s
		}
	}
	for _, s := range next.Steps() {
		if s.Kind == "ingress" {
			continue
		}
		o, ok := before[s.Key]
		if !ok || o.Kind != s.Kind || o.Node != s.Node || o.Owner != s.Owner || !bytes.Equal(o.Goal, s.Goal) || !bytes.Equal(goal(o.Dependencies), goal(s.Dependencies)) || !bytes.Equal(goal(o.Identity), goal(s.Identity)) || !bytes.Equal(goal(o.Activation), goal(s.Activation)) {
			return s.Key, false
		}
		delete(before, s.Key)
	}
	for key := range before {
		return key, false
	}
	return "", true
}
