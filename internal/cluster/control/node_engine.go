// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// NodeEngineRead authorizes reading one node's container engine: the session
// needs ManageCluster, nothing less. It returns the key the node is currently
// known by.
func (p Policy) NodeEngineRead(s state.State, session access.Session, at int64, node string) ([32]byte, error) {
	return p.NodeDirsRead(s, session, at, node)
}

// NodeEngineChangeOperation is the operation name a credential's ceiling
// gives or withholds for engine changes.
const NodeEngineChangeOperation = "node-engine-change"

// NodeEngineChange authorizes changing one node's container engine: what
// NodeEngineRead needs, and the session's operations must include it.
func (p Policy) NodeEngineChange(s state.State, session access.Session, at int64, node string) ([32]byte, error) {
	owner, err := p.NodeDirsRead(s, session, at, node)
	if err != nil {
		return [32]byte{}, err
	}
	p, err = p.Current(s)
	if err != nil {
		return [32]byte{}, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return [32]byte{}, err
	}
	if c.OperationAllowed(session, NodeEngineChangeOperation) != nil {
		return [32]byte{}, access.ErrDenied
	}
	return owner, nil
}
