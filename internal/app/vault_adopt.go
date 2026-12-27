// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// openAdoptedSecret opens the sealed value of an adopted secret on this voter:
// the import window must be open, this voter's own box must open for its own
// item and bundle, and the item's Data must name this very secret
// and exactly the keys the box carries. The plaintext never leaves this
// process; the caller clears it. Every refusal logs its reason, never a value.
func (r *Runtime) openAdoptedSecret(ctx context.Context, q userauth.SecretRequest, object, writeID string) (map[string][]byte, bool) {
	a := q.Adopt
	refuse := func(reason string) (map[string][]byte, bool) {
		logsub.Infof(logsub.Vault, "vault write %s/%s: adopted value refused: %s", q.Realm, q.ID, reason)
		return nil, false
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		logsub.Infof(logsub.Vault, "vault write %s/%s: adopted value waits: %v", q.Realm, q.ID, sfcp.ErrAdmission)
		return nil, false
	}
	var data struct {
		Realm, ID string
		Keys      []string
	}
	if json.Unmarshal(a.Data, &data) != nil || data.Realm != q.Realm || data.ID != object {
		return refuse("the item does not describe this secret")
	}
	// The command that adopted the secret carried no boxes; the digest it
	// recorded covers them. Only data and boxes that give that digest are opened.
	vault, err := r.controlPolicy.Vault(view.State)
	if err != nil {
		return refuse("the vault is unreadable")
	}
	obj, ok := vault.Trees[q.Realm].Object(object)
	if !ok || obj.Adopted == nil || obj.Adopted.OldID != a.OldID {
		return refuse("the secret is not adopted from this item")
	}
	// The value of the adoption itself carries the digest the adoption recorded.
	// The value of a replacing export (the second import) is written before the
	// record moves, so the record still holds the earlier digest: it is accepted
	// only when the write's id is the one the new digest names and the export is
	// not older than the adoption.
	revision := obj.Adopted.OldRevision
	if a.OldRevision != 0 {
		revision = a.OldRevision
	}
	digest := exportbundle.AdoptionDigest(exportbundle.Adoption{Kind: a.Kind, OldID: a.OldID, OldRevision: revision, Data: a.Data, Boxes: a.Boxes, Tag: a.Tag})
	switch {
	case digest == obj.Adopted.ExportDigest:
	case writeID != "" && writeID == secrets.AdoptWriteID(digest) && revision >= obj.Adopted.OldRevision:
	default:
		return refuse("the data and boxes are not the ones the adoption recorded, nor the ones a replacing export names")
	}
	plain, err := r.openImportBox(view, exportbundle.Adoption{Kind: a.Kind, OldID: a.OldID, BundleID: a.BundleID,
		ImportCluster: a.ImportCluster, ImportEpoch: a.ImportEpoch, Data: a.Data, Boxes: a.Boxes, Tag: a.Tag})
	switch {
	case errors.Is(err, errImportWindow):
		return refuse("the export was sealed for another import window, or the cluster is not open to an import")
	case errors.Is(err, exportopen.ErrNoBox):
		return refuse("the export has no box for this voter: export again against the current import recipients")
	case err != nil:
		return refuse("the sealed value does not open for this item and bundle")
	}
	defer clear(plain)
	var values map[string][]byte
	if json.Unmarshal(plain, &values) != nil || len(values) == 0 {
		return refuse("the sealed value is not a set of secret values")
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := slices.Clone(data.Keys)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		for _, v := range values {
			clear(v)
		}
		return refuse("the sealed keys differ from the item's keys")
	}
	return values, true
}
