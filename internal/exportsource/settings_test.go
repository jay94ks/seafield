// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func TestClusterFirewallSkipsDefaultsAndDropsRuleIDs(t *testing.T) {
	if recs, err := ClusterFirewall(firewall.NewCluster()); err != nil || len(recs) != 0 {
		t.Fatalf("defaults: %v %v", recs, err)
	}
	s := firewall.NewCluster()
	s.Policy, s.Revision = firewall.PolicyDrop, 3
	s.Rules = []firewall.Rule{{ID: "c7", Action: "allow", Proto: "tcp", Ports: "443", From: []string{"10.0.0.0/8"}, Required: true}}
	recs, err := ClusterFirewall(s)
	if err != nil || len(recs) != 1 || recs[0].OldID != "cluster" || recs[0].OldRevision != 3 {
		t.Fatalf("%+v %v", recs, err)
	}
	var d FirewallData
	if json.Unmarshal(recs[0].Data, &d) != nil || d.Policy != "drop" || len(d.Rules) != 1 || d.Rules[0].Ports != "443" || !d.Rules[0].Required {
		t.Fatalf("data %s", recs[0].Data)
	}
	if string(recs[0].Data) != `{"Policy":"drop","Rules":[{"Action":"allow","Proto":"tcp","Ports":"443","From":["10.0.0.0/8"],"Required":true}]}` {
		t.Fatalf("the rule id leaked or the shape moved: %s", recs[0].Data)
	}
}

func TestBackupStoresAreNamedByNodeAndName(t *testing.T) {
	recs, err := BackupStores([]BackupStoreSource{
		{Node: "jay2", Name: "usb", Path: "/mnt/usb", Tenants: []string{"b", "a"}, Keep: 3, Revision: 5},
		{Node: "jay1", Name: "main", AllTenants: true},
	}, ids)
	if err != nil || len(recs) != 2 || recs[0].OldID != "jay1/main" || recs[1].OldID != "jay2/usb" || recs[0].OldRevision != 1 {
		t.Fatalf("%+v %v", recs, err)
	}
	var d BackupStoreData
	json.Unmarshal(recs[1].Data, &d)
	if d.Tenants[0] != "a" || d.Keep != 3 || d.Path != "/mnt/usb" {
		t.Fatalf("%+v", d)
	}
}

func TestQuotasCarryOnlyLimitsSomeoneSet(t *testing.T) {
	recs, err := Quotas([]tenancy.NodeLimit{
		{Node: "jay1", Default: true},
		{Tenant: "shop", Node: "jay1", Revision: 4, Owner: [32]byte{1}, Capacity: workload.Resources{CPU: 2000, Memory: 1 << 30}, Networks: 3, MaxIngressRequests: 100},
		{Node: "jay2", Capacity: workload.Resources{CPU: 4000, Memory: 2 << 30}, Swap: 1 << 30},
	}, ids)
	if err != nil || len(recs) != 2 || recs[0].OldID != "/jay2" || recs[1].OldID != "shop/jay1" || recs[1].OldRevision != 4 {
		t.Fatalf("%+v %v", recs, err)
	}
	if string(recs[1].Data) != `{"Tenant":"shop","Node":"jay1","CPU":2000,"Memory":1073741824,"Networks":3,"MaxIngressRequests":100}` {
		t.Fatalf("the owner key leaked or the shape moved: %s", recs[1].Data)
	}
}

func TestDiagnosticsReadsAreOneItemPerAccount(t *testing.T) {
	recs, err := DiagnosticsReads([]control.DiagnosticsReadGrant{{User: "u-b", Nodes: []string{"*"}}, {User: "u-a", Nodes: []string{"jay1", "jay2"}}, {User: "u-c"}}, ids)
	if err != nil || len(recs) != 2 || recs[0].OldID != "u-a" || string(recs[1].Data) != `{"User":"u-b","Nodes":["*"]}` {
		t.Fatalf("%+v %v", recs, err)
	}
}

func TestDNSRecordsSkipEmptyDomainsAndKeepNodeSlots(t *testing.T) {
	n := "jay1"
	recs, err := DNSRecords(map[string]control.DomainRecords{
		"b.example": {Revision: 2, Records: dnsrecords.Records{{ID: "www", Name: "www", Kind: "A", TTL: 60, Slots: []dnsrecords.Slot{{ID: "s1", SourceNode: &n}}}}},
		"a.example": {Revision: 9},
	}, ids)
	if err != nil || len(recs) != 1 || recs[0].OldID != "b.example" || recs[0].OldRevision != 2 {
		t.Fatalf("%+v %v", recs, err)
	}
	var d DNSRecordsData
	if json.Unmarshal(recs[0].Data, &d) != nil || d.Domain != "b.example" || *d.Records[0].Slots[0].SourceNode != "jay1" {
		t.Fatalf("%s", recs[0].Data)
	}
}

func TestImageMergeIsOneItemPerServer(t *testing.T) {
	recs, err := ImageMerge([]string{"jay2", "jay1"}, ids)
	if err != nil || len(recs) != 2 || recs[0].OldID != "jay1" || string(recs[0].Data) != `{"Node":"jay1"}` {
		t.Fatalf("%+v %v", recs, err)
	}
}

func TestNodeShellSkipsTheDefaultPolicy(t *testing.T) {
	if recs, err := NodeShell(access.DefaultNodeShellPolicy(), ids); err != nil || len(recs) != 0 {
		t.Fatalf("%v %v", recs, err)
	}
	p := access.DefaultNodeShellPolicy()
	p.Enabled, p.Revision = true, 6
	p.Nodes = []access.NodeShellNode{{Node: "jay1", Shell: "/bin/bash", Sudo: true}}
	p.Grants = []access.NodeShellGrant{{User: "u-a", Nodes: []string{"jay1"}}}
	recs, err := NodeShell(p, ids)
	if err != nil || len(recs) != 1 || recs[0].OldID != "policy" || recs[0].OldRevision != 6 {
		t.Fatalf("%+v %v", recs, err)
	}
	if string(recs[0].Data) != `{"Enabled":true,"MaxSessions":4,"IdleSeconds":1800,"Nodes":[{"Node":"jay1","Shell":"/bin/bash","Sudo":true}],"Grants":[{"User":"u-a","Nodes":["jay1"]}]}` {
		t.Fatalf("%s", recs[0].Data)
	}
}

func TestCheckerPoliciesCarryTheCurrentPolicyOfEachTenant(t *testing.T) {
	c, err := lifecycle.NewCatalog([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	recs, err := CheckerPolicies(c, nil)
	if err != nil || len(recs) != 0 {
		t.Fatalf("an empty catalog has no item: %v %v", recs, err)
	}
}

func TestCheckerPoliciesKeepOnlyLiveTenants(t *testing.T) {
	c, err := lifecycle.NewCatalog([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	// An empty catalog has no tenant; a tenant outside live is skipped even if it had one.
	if recs, err := CheckerPolicies(c, map[string]bool{"shop": true}); err != nil || len(recs) != 0 {
		t.Fatalf("%v %v", recs, err)
	}
}

func TestAccessSettingsCarryOnlyWhatWasChanged(t *testing.T) {
	if recs, err := AccessSettings(access.NodeCLIPolicy{}, access.ClockPolicy{}, access.AccessPolicy{}, nil); err != nil || len(recs) != 0 {
		t.Fatalf("defaults are no item: %v %v", recs, err)
	}
	recs, err := AccessSettings(access.NodeCLIPolicy{Revision: 2, DisableNodeCLIOperation: true}, access.ClockPolicy{Revision: 3, SkewSeconds: 30}, access.AccessPolicy{Revision: 1, AccessTokenSeconds: 600},
		[]access.VolumeFileFolderGrant{{Tenant: "shop", App: "web", Volume: "data", Prefix: "logs/", User: "u-a", Revision: 5}})
	if err != nil || len(recs) != 4 || recs[0].OldID != "clock" || recs[1].OldID != "node-cli" || recs[2].OldID != "tokens" || recs[3].OldRevision != 5 {
		t.Fatalf("%+v %v", recs, err)
	}
	if string(recs[0].Data) != `{"Setting":"clock","SkewSeconds":30}` || string(recs[3].Data) != `{"Setting":"volume-file-grant","Tenant":"shop","App":"web","Volume":"data","Prefix":"logs/","User":"u-a"}` {
		t.Fatalf("%s | %s", recs[0].Data, recs[3].Data)
	}
}

// ids is the old cluster's node id of each name; the control books store ids.
var ids = map[string]string{"jay1": "jay1", "jay2": "jay2"}

// The books store node ids; the new cluster knows names. An id that differs
// from its name is exported by name everywhere, and an unknown one is refused.
func TestNodeIdsAreExportedAsNames(t *testing.T) {
	m := map[string]string{"p-1": "alpha", "p-2": "beta"}
	if recs, err := BackupStores([]BackupStoreSource{{Node: "p-1", Name: "main"}}, m); err != nil || recs[0].OldID != "alpha/main" || !strings.Contains(string(recs[0].Data), `"Node":"alpha"`) {
		t.Fatalf("%+v %v", recs, err)
	}
	if recs, err := Quotas([]tenancy.NodeLimit{{Node: "p-2"}}, m); err != nil || recs[0].OldID != "/beta" || !strings.Contains(string(recs[0].Data), `"Node":"beta"`) {
		t.Fatalf("%+v %v", recs, err)
	}
	if recs, err := DiagnosticsReads([]control.DiagnosticsReadGrant{{User: "u", Nodes: []string{"p-2", "*"}}}, m); err != nil || string(recs[0].Data) != `{"User":"u","Nodes":["*","beta"]}` {
		t.Fatalf("%+v %v", recs, err)
	}
	if recs, err := ImageMerge([]string{"p-1"}, m); err != nil || recs[0].OldID != "alpha" {
		t.Fatalf("%+v %v", recs, err)
	}
	p := access.DefaultNodeShellPolicy()
	p.Enabled = true
	p.Nodes = []access.NodeShellNode{{Node: "p-1", Shell: "/bin/sh"}}
	p.Grants = []access.NodeShellGrant{{User: "u", Nodes: []string{"p-2"}}}
	if recs, err := NodeShell(p, m); err != nil || !strings.Contains(string(recs[0].Data), `"Node":"alpha"`) || !strings.Contains(string(recs[0].Data), `"Nodes":["beta"]`) {
		t.Fatalf("%+v %v", recs, err)
	}
	src := "p-1"
	docs := map[string]control.DomainRecords{"a.example": {Records: dnsrecords.Records{{ID: "r", Name: "r", Kind: "A", TTL: 60, Slots: []dnsrecords.Slot{{ID: "s", SourceNode: &src}}}}}}
	if recs, err := DNSRecords(docs, m); err != nil || !strings.Contains(string(recs[0].Data), `"SourceNode":"alpha"`) || src != "p-1" {
		t.Fatalf("%+v %v (the input must not change)", recs, err)
	}
	for name, err := range map[string]error{
		"backup": func() error { _, e := BackupStores([]BackupStoreSource{{Node: "p-9", Name: "x"}}, m); return e }(),
		"quota":  func() error { _, e := Quotas([]tenancy.NodeLimit{{Node: "p-9"}}, m); return e }(),
		"merge":  func() error { _, e := ImageMerge([]string{"p-9"}, m); return e }(),
	} {
		if err == nil || !strings.Contains(err.Error(), "p-9") {
			t.Fatalf("%s: an unknown node must be refused by id: %v", name, err)
		}
	}
}
