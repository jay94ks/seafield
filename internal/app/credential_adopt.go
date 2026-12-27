// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// adoptedCredentialData is the Data of a "user-credentials" item: whose
// verifier the sealed box holds (exportsource.CredentialData).
type adoptedCredentialData struct {
	UserID, CredentialID string
	Method               access.Method
}

// adoptCredential stores one exported verifier as a builtin credential record
// sealed under a data key the voters hold. The account must have been adopted
// and must name this verifier reference on this credential; the box must open
// for its own item and bundle under the open import key. Nothing but a reason
// without values is logged, and the plaintext is cleared. A record that is
// already there is the answer of a retried import.
func (r *Runtime) adoptCredential(ctx context.Context, view cluster.View, q api.AdoptCredentialQuery) (api.AdoptCredentialReply, string) {
	refuse := func(code, reason string) (api.AdoptCredentialReply, string) {
		logsub.Infof(logsub.Vault, "adopt-credential %s: refused: %s", q.OldID, reason)
		return api.AdoptCredentialReply{}, code
	}
	ledger := builtinLedger{r}
	if !ledger.Ready() {
		return refuse("unavailable", "this server is not a voter yet")
	}
	var data adoptedCredentialData
	if json.Unmarshal(q.Data, &data) != nil || data.UserID == "" || data.CredentialID == "" {
		return refuse("invalid", "the item does not name an account credential")
	}
	catalog, err := r.controlPolicy.Catalog(view.State)
	if err != nil {
		return refuse("unavailable", "the account catalog is unreadable")
	}
	user, ok := catalog.User(data.UserID)
	if !ok || user.Adopted == nil {
		return refuse("invalid", "the account "+data.UserID+" is not adopted yet")
	}
	var cred access.Credential
	for _, c := range user.Credentials {
		if c.ID == data.CredentialID {
			cred = c
		}
	}
	if cred.ID == "" || cred.VerifierRef != q.OldID || cred.Method != data.Method {
		return refuse("invalid", "the account "+data.UserID+" has no credential "+data.CredentialID+" with this verifier reference")
	}
	method := cred.Method
	if method == access.CompatPassword {
		method = access.Password // the record of a compat password is a password record
	}
	ref, err := credentials.Reference(q.OldID)
	if err != nil || ref.Profile != credentials.BuiltinProfile {
		return refuse("invalid", "the verifier reference is not a builtin one")
	}
	if rec, found, err := ledger.Record(ctx, credentials.BuiltinID(q.OldID)); err != nil {
		return refuse("unavailable", "the builtin store cannot be read")
	} else if found {
		if rec.User != data.UserID || rec.Credential != data.CredentialID || rec.Reference != q.OldID {
			return refuse("invalid", "another credential holds this verifier reference")
		}
		return api.AdoptCredentialReply{Already: true}, "ok"
	}
	material, err := r.openImportBox(view, exportbundle.Adoption{Kind: "user-credentials", OldID: q.OldID, BundleID: q.BundleID,
		ImportCluster: q.ImportCluster, ImportEpoch: q.ImportEpoch, Data: q.Data, Boxes: q.Boxes, Tag: q.Tag})
	switch {
	case errors.Is(err, errImportWindow):
		return refuse("unavailable", "the export was sealed for another import window, or the cluster is not open to an import")
	case errors.Is(err, exportopen.ErrNoBox):
		return refuse("recipients-changed", "the export has no box for this voter: export again against the current import recipients")
	case err != nil:
		return refuse("invalid", "the sealed verifier does not open for this item and bundle")
	}
	defer clear(material)
	var receipt [32]byte
	if _, err = rand.Read(receipt[:]); err != nil {
		return refuse("unavailable", "no random source")
	}
	binding := credentials.Binding{Reference: q.OldID, User: data.UserID, Credential: data.CredentialID, Method: method, At: time.Now().Unix()}
	if err = credentials.NewBuiltinStore(ledger).Put(ctx, ref, hex.EncodeToString(receipt[:]), material, binding); err != nil {
		return refuse("unavailable", "the builtin store did not take the record; retry the item")
	}
	logsub.Infof(logsub.Vault, "adopt-credential %s: stored for account %s credential %s", q.OldID, data.UserID, data.CredentialID)
	return api.AdoptCredentialReply{}, "ok"
}
