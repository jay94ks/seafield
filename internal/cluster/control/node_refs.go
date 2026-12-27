// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// nodeIDActions are the actions whose payload's top-level ID names a server
// (NodeSelection, NodeCordonChange, NodeLifecycleChange, NodeDrainChange,
// NodeForceChange, NodeEndpointChange).
var nodeIDActions = map[string]bool{
	"cordon-node": true, "uncordon-node": true, "pause-node": true, "resume-node": true, "promote-node": true, "demote-node": true,
	"cancel-node-invite": true, "abort-node-join": true, "isolate-node": true, "restore-node": true,
	"remove-node": true, "resume-node-operation": true, "force-remove-node": true, "drain-node": true,
	"set-node-endpoint": true, "rotate-node-identity": true,
}

// nodeListActions are the actions whose payload's top-level lists under
// these keys hold servers (NodeChange: a tenant's servers added and
// removed).
var nodeListActions = map[string]map[string]bool{
	"set-nodes": {"Add": true, "Remove": true},
}

// nodeKeys are the payload keys that name a server, at any depth.
var nodeKeys = map[string]bool{"Node": true, "NodeID": true, "Nodes": true, "DefaultNode": true}

// ResolveNodeRefs is change with every server reference in its payload
// turned into a server id by resolve: what people typed (a node name) is
// replaced, an id stays (resolve returns it). The payload keeps its exact
// encoding otherwise, so a reducer still reads it canonically. CLI and web
// call it before the user signs (devel/design/node-internal-id.md, N3).
func ResolveNodeRefs(change Change, resolve func(string) (string, error)) (Change, error) {
	if len(change.Payload) == 0 {
		return change, nil
	}
	var out bytes.Buffer
	d := json.NewDecoder(bytes.NewReader(change.Payload))
	d.UseNumber()
	if err := rewriteNodeRefs(d, &out, nodeIDActions[change.Action], nodeListActions[change.Action], "", 0, resolve); err != nil {
		return change, err
	}
	if _, err := d.Token(); err != io.EOF {
		return change, ErrCatalog
	}
	change.Payload = out.Bytes()
	return change, nil
}

// ResolveNodeRefsJSON is ResolveNodeRefs on a bare JSON value (a query's
// parameters): only the Node, NodeID, Nodes and DefaultNode keys name
// servers.
func ResolveNodeRefsJSON(raw []byte, resolve func(string) (string, error)) ([]byte, error) {
	var out bytes.Buffer
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := rewriteNodeRefs(d, &out, false, nil, "", 0, resolve); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrCatalog
	}
	return out.Bytes(), nil
}

// rewriteNodeRefs copies one JSON value from d to w. key is the object key
// the value is under; depth 1 is the payload's top level.
func rewriteNodeRefs(d *json.Decoder, w *bytes.Buffer, topID bool, lists map[string]bool, key string, depth int, resolve func(string) (string, error)) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			w.WriteByte('{')
			for i := 0; d.More(); i++ {
				k, err := d.Token()
				name, ok := k.(string)
				if err != nil || !ok {
					return ErrCatalog
				}
				if i > 0 {
					w.WriteByte(',')
				}
				b, _ := json.Marshal(name)
				w.Write(b)
				w.WriteByte(':')
				if err = rewriteNodeRefs(d, w, topID, lists, name, depth+1, resolve); err != nil {
					return err
				}
			}
			if _, err = d.Token(); err != nil {
				return err
			}
			w.WriteByte('}')
		case '[':
			w.WriteByte('[')
			for i := 0; d.More(); i++ {
				if i > 0 {
					w.WriteByte(',')
				}
				// A list under Nodes holds servers; any other list's
				// strings are not references by its key.
				inner := ""
				if key == "Nodes" || depth == 1 && lists[key] {
					inner = "Node"
				}
				if err = rewriteNodeRefs(d, w, false, nil, inner, depth, resolve); err != nil {
					return err
				}
			}
			if _, err = d.Token(); err != nil {
				return err
			}
			w.WriteByte(']')
		default:
			return ErrCatalog
		}
	case string:
		if t != "" && (nodeKeys[key] || topID && depth == 1 && key == "ID") {
			id, err := resolve(t)
			if err != nil {
				return err
			}
			t = id
		}
		b, _ := json.Marshal(t)
		w.Write(b)
	case json.Number:
		w.WriteString(t.String())
	case bool:
		if t {
			w.WriteString("true")
		} else {
			w.WriteString("false")
		}
	case nil:
		w.WriteString("null")
	default:
		return errors.New("unknown JSON token")
	}
	return nil
}
