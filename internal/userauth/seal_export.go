// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sealexport"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// ExportDisabledCode is the method code of an export call refused because the
// cluster's exportable setting is off (set-exportable).
const ExportDisabledCode = "export-disabled"

// SealExportMethod (seal-export): a system administrator (ManageCluster) takes
// secret values and certificate keys out of the cluster, each sealed to the
// recipient key the request names, so the new cluster can adopt them while the
// old master key never leaves. Read only: nothing is written to the cluster.
// The leader answers (every voter holds the master); the whole request is
// refused if any one item cannot be answered, and the refusal names no value.
// The log line carries who asked, how many items of which kinds and the
// recipient's fingerprint, never a value or associated data.
var _ = define(api.SealExportMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.SealExportQuery) (api.SealExportReply, string) {
	req := sealexport.Request{Recipient: q.Recipient}
	for _, it := range q.Items {
		req.Items = append(req.Items, sealexport.Item{Kind: it.Kind, OldID: it.OldID, AAD: it.AAD})
	}
	who := session.User
	if err := req.Check(); err != nil {
		logsub.Warnf(logsub.Vault, "seal-export by %q refused: the request is invalid (%s)", who, refusalAt(err))
		return api.SealExportReply{}, "invalid"
	}
	if err := s.Policy.SealExportRead(view.State, session, time.Now().Unix()); err != nil {
		logsub.Warnf(logsub.Vault, "seal-export by %q refused: the session may not manage the cluster", who)
		return api.SealExportReply{}, "denied"
	}
	if !s.Policy.Exportable(view.State) {
		logsub.Changed(logsub.Vault, "seal-export/exportable", "seal-export by %q refused: the cluster's exportable setting is off", who)
		return api.SealExportReply{}, ExportDisabledCode
	}
	logsub.ClearChanged(logsub.Vault, "seal-export/exportable")
	if s.SealSource == nil {
		logsub.Warnf(logsub.Vault, "seal-export by %q refused: this node cannot open values", who)
		return api.SealExportReply{}, "unavailable"
	}
	boxes, err := sealexport.Seal(req, s.SealSource(ctx))
	if err != nil {
		logsub.Warnf(logsub.Vault, "seal-export by %q for key %s refused: %d items, %s: %s", who, sealexport.Fingerprint(q.Recipient), len(req.Items), kinds(req), refusalAt(err))
		return api.SealExportReply{}, "refused"
	}
	logsub.Infof(logsub.Vault, "seal-export by %q for key %s: %d items, %s", who, sealexport.Fingerprint(q.Recipient), len(boxes), kinds(req))
	out := api.SealExportReply{Boxes: make([]api.SealExportBox, 0, len(boxes))}
	for _, b := range boxes {
		out.Boxes = append(out.Boxes, api.SealExportBox{Kind: b.Kind, OldID: b.OldID, OldRevision: b.OldRevision, Box: b.Box, Tag: b.Tag})
	}
	return out, "ok"
})

// kinds counts the request's items by kind, for the log line.
func kinds(q sealexport.Request) string {
	var secrets, certs, credentials int
	for _, it := range q.Items {
		switch it.Kind {
		case sealexport.KindSecret:
			secrets++
		case sealexport.KindCert:
			certs++
		case sealexport.KindCredential:
			credentials++
		}
	}
	return "secrets=" + strconv.Itoa(secrets) + " certs=" + strconv.Itoa(certs) + " user-credentials=" + strconv.Itoa(credentials)
}

// refusalAt names the item a refusal stopped at (its old ID only), or the
// reason class for a refusal of the request itself.
func refusalAt(err error) string {
	var r sealexport.Refusal
	switch {
	case errors.As(err, &r) && r.OldID != "":
		return "at old id " + r.OldID
	case errors.Is(err, sealexport.ErrTooLarge):
		return "the answer would be too large"
	default:
		return "the request is malformed"
	}
}

// SealExport asks peer (a voter) for the items sealed to q.Recipient.
func (c Client) SealExport(ctx context.Context, peer sfcp.Peer, session access.Session, q api.SealExportQuery) (api.SealExportReply, error) {
	return call(ctx, c, peer, session, api.SealExportMethod, q)
}
