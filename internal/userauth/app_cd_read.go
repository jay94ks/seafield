// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (c Client) AppDeliveryHistory(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, app, after string) (control.AppCDHistoryPage, error) {
	q := control.AppCDReadRequest{App: app}
	if !q.Valid(true) || tenant == "" {
		return control.AppCDHistoryPage{}, access.ErrInvalid
	}
	page, err := call(ctx, c, peer, session, api.AppCDHistoryMethod, api.AppCDHistoryQuery{Tenant: tenant, App: app, After: after})
	if err != nil {
		return control.AppCDHistoryPage{}, err
	}
	p := &page
	if p.Schema != 1 || p.Tenant != tenant || p.App != app || len(p.Records) > 16 || len(p.Next) > 1536 {
		return control.AppCDHistoryPage{}, sfcp.ErrFrame
	}
	previous := ^uint64(0)
	for i, row := range p.Records {
		if row.Sequence == 0 || i > 0 && row.Sequence >= previous || row.Sequence < p.First || row.Sequence > p.Last {
			return control.AppCDHistoryPage{}, sfcp.ErrFrame
		}
		previous = row.Sequence
	}
	return *p, nil
}

// A changed snapshot fails explicitly; neither field nor diff reads retry from
// a new candidate or silently mix the original parts with a new source.
func collectCDSnapshot(tenant, app, kind string, read func(int, [32]byte) (*control.AppCDSnapshotPart, error)) ([]byte, error) {
	var raw []byte
	var digest [32]byte
	length := 0
	for i := 0; ; i++ {
		p, err := read(i, digest)
		if err != nil {
			return nil, err
		}
		if p == nil || p.Schema != 1 || p.Tenant != tenant || p.App != app || p.Kind != kind || p.Part != i || p.Length < 1 || p.Length > 16<<20 || p.Digest == ([32]byte{}) {
			return nil, sfcp.ErrFrame
		}
		if i == 0 {
			length, digest = p.Length, p.Digest
		} else if p.Length != length || p.Digest != digest {
			return nil, sfcp.ErrFrame
		}
		if len(p.Data) != min(deployment.ArtifactPartBytes, length-len(raw)) {
			return nil, sfcp.ErrFrame
		}
		raw = append(raw, p.Data...)
		if len(raw) == length {
			if sha256.Sum256(raw) != digest {
				return nil, sfcp.ErrFrame
			}
			return raw, nil
		}
	}
}

func (c Client) AppDeliveryDiff(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, app string) (control.AppCDDiff, error) {
	q := control.AppCDReadRequest{App: app}
	if tenant == "" || !q.Valid(false) {
		return control.AppCDDiff{}, access.ErrInvalid
	}
	raw, err := collectCDSnapshot(tenant, app, "diff", func(part int, digest [32]byte) (*control.AppCDSnapshotPart, error) {
		q.Part, q.Digest = part, digest
		got, err := call(ctx, c, peer, session, api.AppCDDiffMethod, api.AppCDDiffQuery{Tenant: tenant, Read: q})
		return &got, err
	})
	if err != nil {
		return control.AppCDDiff{}, err
	}
	var out control.AppCDDiff
	if json.Unmarshal(raw, &out) != nil || out.Schema != 1 || out.Tenant != tenant || out.App != app || out.ChangeCount != len(out.Changes) {
		return control.AppCDDiff{}, sfcp.ErrFrame
	}
	if out.Replacement != nil && !out.Replacement.Valid(tenant, app) {
		return control.AppCDDiff{}, sfcp.ErrFrame
	}
	return out, nil
}
