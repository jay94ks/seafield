// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// vpnImportTarget runs the importer's steps through the real reducers.
type vpnImportTarget struct {
	f *backupCoreFixture
	n *int
}

func (r vpnImportTarget) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	out := map[string]exportbundle.Adopted{}
	if kind != "virtual-apps" && kind != "vpn-addresses" {
		return out, nil
	}
	items, err := r.f.p.Adopted(r.f.s, kind)
	for id, it := range items {
		out[id] = exportbundle.Adopted{Digest: it.Digest, NewID: it.NewID}
	}
	return out, err
}

func (r vpnImportTarget) CanReplace(string) bool { return true }

func (r vpnImportTarget) Adopt(_ context.Context, a exportbundle.Adoption) (string, error) {
	f := r.f
	action := map[string]string{"virtual-apps": AdoptVirtualAppAction, "vpn-addresses": AdoptVPNAddressAction}[a.Kind]
	raw, err := ChangeBytes(action, "admin", 0, a)
	if err != nil {
		return "", err
	}
	var change Change
	if err = json.Unmarshal(raw, &change); err != nil {
		return "", err
	}
	*r.n++
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("import-%d", *r.n), RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		return "", err
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != state.Applied {
		return "", fmt.Errorf("%s %s: %v %s %v", a.Kind, a.OldID, res.Code, res.Reason, err)
	}
	f.s = next
	return a.OldID, nil
}

// vpnBundle is an export of one virtual app "home" with pool, and the given
// addresses of it by key.
func vpnBundle(t *testing.T, id, pool string, rows map[string]string) exportbundle.Bundle {
	t.Helper()
	b := exportbundle.Bundle{ID: id}
	item := func(kind, oldID string, data any) {
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		b.Items = append(b.Items, exportbundle.Item{Kind: kind, OldID: oldID, OldRevision: 1, Data: raw})
	}
	app := virtualApp("home", pool)
	app.Gateways = []string{oldNodeA}
	item("virtual-apps", "tenant/home", app)
	for key, address := range rows {
		item("vpn-addresses", "tenant/home/admin/"+key, VPNAddressAdoption{Tenant: "tenant", App: "home", User: "admin", Credential: key, Pool: pool, Address: address})
	}
	return b
}

// A second export: an address passes to another key, two keys exchange theirs,
// and the app changes its pool after every address was given up.
func TestSecondImportOfVPNAddresses(t *testing.T) {
	const pool = "10.8.2.0/24"
	for name, c := range map[string]struct {
		pool  string
		first map[string]string
		then  map[string]string
	}{
		"passed on": {pool, map[string]string{"phone": "10.8.2.2"}, map[string]string{"laptop": "10.8.2.2"}},
		"exchanged": {pool, map[string]string{"phone": "10.8.2.2", "laptop": "10.8.2.3"}, map[string]string{"phone": "10.8.2.3", "laptop": "10.8.2.2"}},
		"new pool":  {"10.8.3.0/24", map[string]string{"phone": "10.8.2.2"}, map[string]string{}},
		"moved":     {"10.8.3.0/24", map[string]string{"phone": "10.8.2.2"}, map[string]string{"phone": "10.8.3.2"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := vpnAddressFixture(t)
			f.apply("node", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
			tg, ctx := vpnImportTarget{f, new(int)}, context.Background()
			if _, err := exportbundle.Import(ctx, tg, vpnBundle(t, "b1", pool, c.first)); err != nil {
				t.Fatal(err)
			}
			second := vpnBundle(t, "b2", c.pool, c.then)
			if _, err := exportbundle.Plan(ctx, tg, second); err != nil {
				t.Fatal(err)
			}
			if _, err := exportbundle.Import(ctx, tg, second); err != nil {
				t.Fatal(err)
			}
			b, err := f.p.VPNAddresses(f.s)
			if err != nil || len(b.Addresses) != len(c.then) {
				t.Fatalf("addresses: %+v %v", b, err)
			}
			for key, want := range c.then {
				if got, _ := b.Lookup("tenant", "home", "admin", key); got.Address != want {
					t.Fatalf("%s: %s, want %s", key, got.Address, want)
				}
			}
			apps, err := f.p.VirtualApps(f.s)
			if got, _ := apps.Lookup("tenant", "home"); err != nil || got.Pool != c.pool {
				t.Fatalf("pool: %+v %v", got, err)
			}
		})
	}
}
