// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

var _ = define(api.ImportRecipientsMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, _ api.ImportRecipientsQuery) (api.ImportRecipientsReply, string) {
	if !s.manageCluster(view, session) {
		return api.ImportRecipientsReply{}, "denied"
	}
	k, err := s.Policy.ImportKey(view.State)
	if err != nil {
		logsub.Warnf(logsub.Vault, "import-recipients: the import window book is unreadable: %v", err)
		return api.ImportRecipientsReply{}, "unavailable"
	}
	reply := api.ImportRecipientsReply{Open: k.Open, Revision: k.Revision}
	if !k.Open {
		return reply, "ok"
	}
	r, missing, err := s.Policy.ImportRecipients(view.State)
	if err != nil {
		logsub.Warnf(logsub.Vault, "import-recipients: the recipients cannot be read: %v", err)
		return api.ImportRecipientsReply{}, "unavailable"
	}
	total := len(r.Voters) + len(missing)
	reply.Voters, reply.Needed, reply.Missing = total, control.Quorum(total), missing
	if r.Verify() != nil || !control.Enough(len(r.Voters), total) {
		// Fewer voters have a valid signed seal key than a quorum (a new
		// cluster's voters publish a moment after they start, and a voter that
		// rotated its identity must publish again): no document, and the
		// numbers say why. The caller shows them; the log keeps the change.
		logsub.Changed(logsub.Vault, "import-recipients/none", "import-recipients: %d of %d voters have a valid signed seal key (a majority is %d); voters without one: %s", len(r.Voters), total, reply.Needed, missingNames(missing))
		return reply, "ok"
	}
	logsub.ClearChanged(logsub.Vault, "import-recipients/none")
	reply.Recipients, reply.Fingerprint = r, r.Fingerprint()
	return reply, "ok"
})

// ImportRecipients reads the cluster's import window and, while it is open,
// the voters to seal an export to.
func (c Client) ImportRecipients(ctx context.Context, peer sfcp.Peer, session access.Session) (api.ImportRecipientsReply, error) {
	r, err := call(ctx, c, peer, session, api.ImportRecipientsMethod, api.ImportRecipientsQuery{})
	if err != nil {
		return api.ImportRecipientsReply{}, err
	}
	if r.Fingerprint != "" && (!r.Open || r.Recipients.Verify() != nil || r.Fingerprint != r.Recipients.Fingerprint()) || r.Open && r.Fingerprint == "" && r.Needed == 0 {
		return api.ImportRecipientsReply{}, sfcp.ErrFrame
	}
	return r, nil
}

// missingNames names voters by node name and the short fingerprint of their
// identity key.
func missingNames(missing []control.MissingVoter) string {
	if len(missing) == 0 {
		return "none"
	}
	out := make([]string, len(missing))
	for i, m := range missing {
		out[i] = m.Name + " (" + exportseal.Fingerprint(m.Key) + ")"
	}
	return strings.Join(out, ", ")
}
