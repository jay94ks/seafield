// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) AppSource(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.AppSourceSelection) (control.AppSourcePart, error) {
	if tenant == "" || !q.Valid(false) {
		return control.AppSourcePart{}, access.ErrInvalid
	}
	return call(ctx, c, peer, session, api.AppSourceMethod, api.AppSourceQuery{Tenant: tenant, Selection: q})
}

func (c Client) AppRevisions(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.AppSourceSelection, after string) (control.AppRevisionsPage, error) {
	if tenant == "" || !q.Valid(true) {
		return control.AppRevisionsPage{}, access.ErrInvalid
	}
	return call(ctx, c, peer, session, api.AppRevisionsMethod, api.AppRevisionsQuery{Tenant: tenant, Selection: q, After: after})
}

// ReadAppSource assembles immutable, bounded parts. A new current version or
// leader cannot splice another document into the first part's revision/digest.
func (c Client) ReadAppSource(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.AppSourceSelection) ([]byte, control.AppRevisionView, error) {
	if q.Part != 0 || !q.Valid(false) {
		return nil, control.AppRevisionView{}, access.ErrInvalid
	}
	var version control.AppRevisionView
	var raw []byte
	length := 0
	var digest [32]byte
	var first control.AppLocalPending
	section := q.Section
	if section == "" {
		section = "source"
	}
	for part := 0; ; part++ {
		q.Part = part
		got, err := c.AppSource(ctx, peer, session, tenant, q)
		if err != nil {
			return nil, control.AppRevisionView{}, err
		}
		p := &got
		pending := section == "pending-local"
		if p.Part != part || p.Section != section || p.Version.Revision == 0 || p.Version.Tenant != tenant || (q.Standalone == "" && p.Version.App != q.App || q.Standalone != "" && p.Standalone != q.Standalone) || q.Deployment != "" && p.Version.Deployment != q.Deployment || q.Revision != 0 && p.Version.Revision != q.Revision || !pending && !p.Version.OriginalRetained || pending != (p.Pending != nil) {
			return nil, control.AppRevisionView{}, sfcp.ErrFrame
		}
		if part == 0 {
			version = p.Version
			length, digest = version.Length, version.Digest
			if section == "overlays" {
				length, digest = version.OverlayLength, version.OverlayDigest
			}
			if section == "local-services" {
				length, digest = version.LocalLength, version.LocalDigest
			}
			if pending {
				length, digest, first = p.Pending.Length, p.Pending.Digest, *p.Pending
			}
			if length <= 0 || length > deployment.ArtifactMaxBytes || digest == ([32]byte{}) || q.Digest != ([32]byte{}) && q.Digest != digest {
				return nil, control.AppRevisionView{}, sfcp.ErrFrame
			}
			q.Digest, q.Deployment = digest, version.Deployment
			if !pending {
				q.Revision = version.Revision
			}
		} else if pending && *p.Pending != first {
			return nil, control.AppRevisionView{}, sfcp.ErrFrame
		} else if p.Version.Digest != version.Digest || p.Version.Length != version.Length || p.Version.OverlayDigest != version.OverlayDigest || p.Version.OverlayLength != version.OverlayLength || p.Version.LocalDigest != version.LocalDigest || p.Version.LocalLength != version.LocalLength || p.Version.LocalRevision != version.LocalRevision || p.Version.LocalActor != version.LocalActor {
			return nil, control.AppRevisionView{}, sfcp.ErrFrame
		}
		if len(p.Data) != min(deployment.ArtifactPartBytes, length-len(raw)) {
			return nil, control.AppRevisionView{}, sfcp.ErrFrame
		}
		raw = append(raw, p.Data...)
		if len(raw) == length {
			if sha256.Sum256(raw) != digest {
				return nil, control.AppRevisionView{}, sfcp.ErrFrame
			}
			return raw, version, nil
		}
	}
}
