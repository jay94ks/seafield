// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
)

// NodeIDFile is the file in node.yaml data that holds this server's
// internal id (devel/design/node-internal-id.md). Init and join write it
// before the installation record, which holds the same id.
const NodeIDFile = "node-id"

// ReadNodeID is this server's id from data/node-id, or "" before init or
// join gave one.
func ReadNodeID(stateDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, NodeIDFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := strings.TrimSuffix(string(raw), "\n")
	if !nodeIDText(id) {
		return "", errors.New("data/" + NodeIDFile + " is not a server id (16 hex digits)")
	}
	return id, nil
}

// WriteNodeID records this server's id in data/node-id. An existing file
// must hold the same id.
func WriteNodeID(stateDir, id string) error {
	if !nodeIDText(id) {
		return errors.New("not a server id")
	}
	if old, err := ReadNodeID(stateDir); err != nil || old != "" {
		if err == nil && old != id {
			err = errors.New("data/" + NodeIDFile + " holds another server id")
		}
		return err
	}
	path := filepath.Join(stateDir, NodeIDFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ValidNodeName is the grammar of a server name (node.yaml name): a
// lowercase letter, then lowercase letters, digits or hyphens, at most 63,
// never in a server id's text form.
func ValidNodeName(s string) bool {
	if nodeIDText(s) || len(s) < 1 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}

func nodeIDText(s string) bool { return nodeid.Text(s) }

// Named is c with its name filled for a configuration built in code that
// gives only a name-shaped ID (tests): that ID is then both the name and a
// fixed id. node.yaml always gives a name, and its id comes from
// data/node-id.
func Named(c Node) Node {
	if c.Node.Name == "" && ValidNodeName(c.Node.ID) {
		c.Node.Name = nodeid.Name(c.Node.ID)
	}
	return c
}

// PeerName is how people call peer p: its name, or its id when it has none.
func PeerName(p Peer) nodeid.Name {
	if p.Name != "" {
		return p.Name
	}
	// A fixture's name-shaped id is also its name (Named).
	return nodeid.Name(p.ID)
}

// WriteNodeIDIfAny records id when it is a server id; a fixed name-shaped id
// (Named) is given by the configuration each time and never stored.
func WriteNodeIDIfAny(stateDir, id string) error {
	if !nodeIDText(id) {
		return nil
	}
	return WriteNodeID(stateDir, id)
}
