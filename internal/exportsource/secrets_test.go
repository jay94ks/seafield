// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/secrets"
)

// vaultTree builds a tree through the decoder. The mirror struct has the
// field order the canonical encoding requires.
func vaultTree(t *testing.T, realm string, objs ...secrets.Object) secrets.Tree {
	t.Helper()
	type rec struct {
		Schema       uint8
		Cluster      [32]byte
		Tenant, Root string
		Revision     uint64
		Objects      []secrets.Object
		WriteEpoch   uint64
		Profiles     []secrets.WriteProfile
		Writes       []secrets.WriteRecord
	}
	slices.SortFunc(objs, func(a, b secrets.Object) int { return strings.Compare(a.ID, b.ID) }) // the canonical order
	raw, err := json.Marshal(rec{Schema: 1, Cluster: [32]byte{1}, Tenant: realm, Root: "root", Revision: 9, Objects: objs, WriteEpoch: 1, Profiles: nil, Writes: nil})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := secrets.DecodeTree(raw)
	if err != nil {
		t.Fatalf("fixture tree: %v", err)
	}
	return tr
}

func obj(id, parent string, kind secrets.Kind, entries ...string) secrets.Object {
	o := secrets.Object{ID: id, Parent: parent, Kind: kind, Generation: 1, Revision: 3, PolicyRevision: 1, Status: secrets.Active, Entries: entries,
		ACL: secrets.ACL{Users: []string{}, Services: []string{}, DenyUsers: []string{}, DenyServices: []string{}, TenantGrants: []string{}}}
	if kind == secrets.Secret {
		o.Reference = secrets.Reference{Profile: secrets.BuiltinProfile, Object: id, Revision: 5, Keys: []string{"password", "user"}}
	}
	return o
}

func TestVaultRecordsCarryMetadataAndNeverAValue(t *testing.T) {
	tr := vaultTree(t, "",
		obj("root", "", secrets.Group, "db", "apps"),
		obj("db", "root", secrets.Group, "token"),
		obj("token", "db", secrets.Secret),
		obj("apps", "root", secrets.Group),
	)
	groups, recs, err := VaultRecords(map[string]secrets.Tree{"": tr})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || groups[0].OldID != "/db" || groups[1].OldID != "/root" || groups[1].Depth != 0 || groups[0].HasSecret {
		t.Fatalf("groups = %+v", groups)
	}
	var root GroupData
	if err := json.Unmarshal(groups[1].Data, &root); err != nil || root.Parent != "" || strings.Join(root.Order, ",") != "db" {
		t.Fatalf("root = %s (the apps group must not be listed)", groups[1].Data)
	}
	if len(recs) != 1 || recs[0].OldID != "/token" || !recs[0].HasSecret || recs[0].OldRevision != 5 {
		t.Fatalf("secrets = %+v", recs)
	}
	var d SecretData
	if err := json.Unmarshal(recs[0].Data, &d); err != nil || d.Parent != "db" || strings.Join(d.Keys, ",") != "password,user" || d.Reference != nil {
		t.Fatalf("data = %s err %v", recs[0].Data, err)
	}
}

func TestVaultRecordsExternalSecretMovesByReferenceOnly(t *testing.T) {
	ext := obj("ext", "root", secrets.Secret)
	ext.Reference = secrets.Reference{Profile: "vault-main", Object: "kv/ext", Revision: 2, Keys: []string{"k"}}
	tr := vaultTree(t, "", obj("root", "", secrets.Group, "ext"), ext)
	_, recs, err := VaultRecords(map[string]secrets.Tree{"": tr})
	if err != nil || len(recs) != 1 || recs[0].HasSecret {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	var d SecretData
	if json.Unmarshal(recs[0].Data, &d) != nil || d.Reference == nil || d.Reference.Profile != "vault-main" {
		t.Fatalf("data = %s", recs[0].Data)
	}
}

func TestVaultRecordsRefuseWhatIsInFlight(t *testing.T) {
	pending := obj("p", "root", secrets.Secret)
	pending.Status = secrets.ReferencePending
	pending.Reference = secrets.Reference{Profile: secrets.BuiltinProfile, Object: "p", Keys: []string{"k"}}
	tr := vaultTree(t, "", obj("root", "", secrets.Group, "p"), pending)
	if _, _, err := VaultRecords(map[string]secrets.Tree{"": tr}); err == nil || !strings.Contains(err.Error(), "reference-pending") {
		t.Fatalf("err = %v", err)
	}
}

func TestVaultRecordsCarryOrderAndDepth(t *testing.T) {
	// "a" is a child of "z": by old ID it sorts first, by Depth it comes after.
	tr := vaultTree(t, "",
		obj("root", "", secrets.Group, "z"),
		obj("z", "root", secrets.Group, "b", "a"),
		obj("a", "z", secrets.Secret),
		obj("b", "z", secrets.Secret),
	)
	groups, recs, err := VaultRecords(map[string]secrets.Tree{"": tr})
	if err != nil || len(groups) != 2 {
		t.Fatalf("groups=%+v err=%v", groups, err)
	}
	var g GroupData
	if err := json.Unmarshal(groups[1].Data, &g); err != nil || groups[1].OldID != "/z" || strings.Join(g.Order, ",") != "b,a" || groups[1].Depth != 1 {
		t.Fatalf("group = %s depth %d", groups[1].Data, groups[1].Depth)
	}
	if len(recs) != 2 || recs[0].Depth != 2 || recs[1].Depth != 2 {
		t.Fatalf("secrets = %+v", recs)
	}
}
