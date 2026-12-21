// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// NodeDirsRead authorizes browsing one node's directories (names only): the
// session needs ManageCluster, nothing less. It returns the key the node is
// currently known by.
func (p Policy) NodeDirsRead(s state.State, session access.Session, at int64, node string) ([32]byte, error) {
	p, err := p.Current(s)
	if err != nil {
		return [32]byte{}, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return [32]byte{}, err
	}
	if err = c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, ""); err != nil {
		return [32]byte{}, access.ErrDenied
	}
	return p.nodeOwner(s, node)
}

// SealExportRead authorizes the seal-export call: the session needs
// ManageCluster at cluster scope, nothing less (the same standing as browsing a
// node's directories, and nobody below it).
func (p Policy) SealExportRead(s state.State, session access.Session, at int64) error {
	p, err := p.Current(s)
	if err != nil {
		return err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return err
	}
	if err = c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, ""); err != nil {
		return access.ErrDenied
	}
	return nil
}
