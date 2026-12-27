// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// FolderBuildPlace is where an allowed folder build goes: the tenant's build
// policy, the builder node's storage under it and the key that node has now.
type FolderBuildPlace struct {
	Policy imagebuild.Policy
	Root   imagebuild.NodeRoot
	Owner  [32]byte
}

// FolderBuildPlace judges whether session may send a folder build of tenant to
// node. It only reads s. The code is "ok", "denied", "no-policy" or
// "not-builder".
func (p Policy) FolderBuildPlace(s state.State, session access.Session, at int64, tenant, node string) (FolderBuildPlace, string) {
	return p.folderPlace(s, session, at, "begin-image-build", tenant, node)
}

// FolderContextPlace is FolderBuildPlace for the ZIP of an upload context,
// which needs the permission to publish it.
func (p Policy) FolderContextPlace(s state.State, session access.Session, at int64, tenant, node string) (FolderBuildPlace, string) {
	return p.folderPlace(s, session, at, "publish-build-zip", tenant, node)
}

func (p Policy) folderPlace(s state.State, session access.Session, at int64, action, tenant, node string) (FolderBuildPlace, string) {
	none := FolderBuildPlace{}
	p, err := p.Current(s)
	if err != nil || at <= 0 || !validID(tenant) {
		return none, "denied"
	}
	c, err := p.Catalog(s)
	if err != nil || c.OperationAllowed(session, action) != nil || c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.ManageRegistry, "") != nil {
		return none, "denied"
	}
	return p.folderBuilder(s, tenant, node)
}

// folderBuilder is where the tenant's build policy places a build on node.
func (p Policy) folderBuilder(s state.State, tenant, node string) (FolderBuildPlace, string) {
	none := FolderBuildPlace{}
	b, err := p.ImageBuilds(s)
	if err != nil {
		return none, "denied"
	}
	record, found := b.Policy(tenant)
	if !found || record.Deleted {
		return none, "no-policy"
	}
	members, err := p.Members(s)
	if err != nil {
		return none, "denied"
	}
	for _, root := range record.Spec.Nodes {
		if root.Node != node {
			continue
		}
		entry, ok := members.Entry(node)
		if !ok {
			break
		}
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil {
			break
		}
		return FolderBuildPlace{Policy: record.Spec.Own(), Root: root, Owner: key}, "ok"
	}
	return none, "not-builder"
}
