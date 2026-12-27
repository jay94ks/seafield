// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestExternalRegistriesCarryReferencesNeverValues(t *testing.T) {
	recs, err := ExternalRegistries([]ExternalRegistry{
		{Spec: images.Source{Tenant: "shop", ID: "hub", Authority: "registry.example.com", Repository: "shop/**", Enabled: true, Auth: "basic",
			Credential: &images.SourceCredential{Realm: "shop", ID: "hub-cred", UsernameKey: "user", PasswordKey: "password"}}, Revision: 3},
		{Spec: images.Source{ID: "base", Authority: "docker.io", Repository: "**", Enabled: true}, Revision: 1},
	})
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if recs[0].OldID != "external//base" || recs[1].OldID != "external/shop/hub" || recs[1].OldRevision != 3 || recs[1].HasSecret {
		t.Fatalf("ids/revisions: %+v", recs)
	}
	d := string(recs[1].Data)
	if !strings.Contains(d, `"Type":"external"`) || !strings.Contains(d, `"UsernameKey":"user"`) || !strings.Contains(d, `"ID":"hub-cred"`) {
		t.Fatalf("data = %s", d)
	}
}

func TestHostedRegistriesNeedTheirVolumeExported(t *testing.T) {
	spec := registry.Specification{Tenant: "shop", ID: "r1", Node: "jay1", Address: "10.0.0.1:5000", Authority: "reg.example.com", Enabled: true,
		Volume: volumes.Scope{Tenant: "shop", Registry: "r1", ID: "blobs"}}
	key := spec.Volume.Key()
	recs, err := HostedRegistries([]HostedRegistry{{Spec: spec, Revision: 4}}, map[string]bool{key: true})
	if err != nil || len(recs) != 1 || recs[0].OldID != "hosted/shop/r1" || recs[0].OldRevision != 4 || recs[0].HasSecret {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	if d := string(recs[0].Data); !strings.Contains(d, `"Type":"hosted"`) || !strings.Contains(d, `"Authority":"reg.example.com"`) {
		t.Fatalf("data = %s", d)
	}
	if strings.Contains(string(recs[0].Data), "Life") {
		t.Fatal("a first registry writes a Life", string(recs[0].Data))
	}
	// A registry created over a deleted one says which data folder holds its
	// images.
	recs, err = HostedRegistries([]HostedRegistry{{Spec: spec, Revision: 6, Life: 5}}, map[string]bool{key: true})
	if err != nil || len(recs) != 1 || !strings.Contains(string(recs[0].Data), `"Life":5`) {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	_, err = HostedRegistries([]HostedRegistry{{Spec: spec, Revision: 4}}, map[string]bool{})
	if err == nil || !strings.Contains(err.Error(), "shop/r1") || !strings.Contains(err.Error(), key) {
		t.Fatalf("a registry whose volume is not exported must be refused by name: %v", err)
	}
}

func TestTenantSourcesOffSkipsTenantsThatSwitchedNothingOff(t *testing.T) {
	recs, err := TenantSourcesOff(map[string][]string{"shop": {"x", "builtin"}, "idle": nil}, map[string]uint64{"shop": 3})
	if err != nil || len(recs) != 1 || recs[0].OldID != "sources-off/shop" || recs[0].OldRevision != 3 {
		t.Fatalf("%+v %v", recs, err)
	}
	if string(recs[0].Data) != `{"Type":"sources-off","Tenant":"shop","Disabled":["builtin","x"]}` {
		t.Fatalf("%s", recs[0].Data)
	}
}
