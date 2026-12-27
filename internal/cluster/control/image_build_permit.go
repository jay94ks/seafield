// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// FolderPermitWait is the longest a folder build may wait for room.
const FolderPermitWait = 600

// folderPermitSkew is how far the signer's clock may be ahead.
const folderPermitSkew = 120

// ErrBuildPermit is every refusal of a folder build permit; the message says
// which check failed.
var ErrBuildPermit = errors.New("the folder build permit is refused")

// FolderPermit judges a folder build permit presented by peer on the current
// state. It only reads s.
func (p Policy) FolderPermit(s state.State, peer [32]byte, at int64, signed buildpermit.Signed) (FolderBuildPlace, error) {
	refuse := func(format string, args ...any) (FolderBuildPlace, error) {
		return FolderBuildPlace{}, fmt.Errorf("%w: "+format, append([]any{ErrBuildPermit}, args...)...)
	}
	permit, session := signed.Permit, signed.Session
	p, err := p.Current(s)
	if err != nil {
		return refuse("the cluster state cannot be read: %v", err)
	}
	switch {
	case !permit.Shape() || !(imagebuild.ContextSpec{Repository: permit.Repository, Tags: permit.Tags, Dockerfile: permit.Dockerfile}).ValidImage() || permit.Cluster != p.Cluster:
		return refuse("it is malformed or of another cluster")
	case !signed.Valid():
		return refuse("the signature does not match its content")
	case permit.SignedAt > at+folderPermitSkew:
		return refuse("it is signed in the future")
	case at >= permit.Until:
		return refuse("it ended at %d", permit.Until)
	}
	c, err := p.Catalog(s)
	if err != nil {
		return refuse("the accounts cannot be read: %v", err)
	}
	// The session may have expired since; the account, its credential and its
	// roles are judged as they are now.
	if err := errors.Join(c.OperationAllowed(session, "begin-image-build"), c.AuthorizeAccepted(session, p.Cluster, permit.SignedAt, permit.Tenant, access.ManageRegistry, "")); err != nil {
		return refuse("the account may not build for the tenant: %v", err)
	}
	place, code := p.folderBuilder(s, permit.Tenant, permit.Node)
	if code != "ok" {
		return refuse("the tenant's build policy: %s", code)
	}
	switch {
	case place.Owner != peer:
		return refuse("it names node %s and another node presents it", permit.Node)
	case uint64(permit.Until-permit.SignedAt) > FolderPermitWait+place.Policy.Seconds:
		return refuse("it lasts longer than a build may")
	}
	return place, nil
}

// FolderPermitImage is FolderPermit for one image the build reads: an image the
// permit names, or the builder image of the policy.
func (p Policy) FolderPermitImage(s state.State, peer [32]byte, at int64, signed buildpermit.Signed, reference string) (FolderBuildPlace, error) {
	place, err := p.FolderPermit(s, peer, at, signed)
	if err != nil {
		return place, err
	}
	if reference != place.Policy.BuilderImage && !slices.Contains(signed.Permit.Images, reference) {
		return FolderBuildPlace{}, fmt.Errorf("%w: it does not name the image %s", ErrBuildPermit, reference)
	}
	return place, nil
}

// FolderBuilderKey is the key of node where tenant's build policy builds on
// it.
func (p Policy) FolderBuilderKey(s state.State, tenant, node string) ([32]byte, bool) {
	p, err := p.Current(s)
	if err != nil {
		return [32]byte{}, false
	}
	place, code := p.folderBuilder(s, tenant, node)
	return place.Owner, code == "ok"
}
