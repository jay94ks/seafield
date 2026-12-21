// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// openAdoptedSecret opens the sealed value of an adopted secret on this voter:
// the import key must be open, the box must open for its own item and bundle
// under this cluster's key, and the item's Data must name this very secret
// and exactly the keys the box carries. The plaintext never leaves this
// process; the caller clears it. Every refusal logs its reason, never a value.
func (r *Runtime) openAdoptedSecret(ctx context.Context, q userauth.SecretRequest) (map[string][]byte, bool) {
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
	key, err := r.controlPolicy.ImportKey(view.State)
	if err != nil {
		return refuse("the import key state is unreadable")
	}
	if !key.Open {
		return refuse("the cluster is not open to an import")
	}
	private, err := r.deriveImportKey(ctx, key.Epoch)
	if err != nil {
		return refuse("this voter has no master key yet")
	}
	defer private.Destroy()
	var data struct {
		Realm, ID string
		Keys      []string
	}
	if json.Unmarshal(a.Data, &data) != nil || data.Realm != q.Realm || data.ID != q.ID {
		return refuse("the item does not describe this secret")
	}
	aad := exportbundle.AAD(exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data}, a.BundleID, private.Public())
	plain, err := exportseal.Open(private, aad, a.Sealed)
	if err != nil {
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
