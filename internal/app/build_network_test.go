// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"net/netip"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/storage"
)

// A build's network is in this node's isolation as a managed network of its
// own, and only its own container joins it.
func TestBuildNetworkIsIsolatedAndAdmitsItsContainer(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{reports: db, Identity: id, owner: strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)}
	put := func(job byte, tenant, prefix string) buildNetworkRecord {
		row := buildNetworkRecord{Schema: 1, Job: [32]byte{job}, Tenant: tenant, Container: "build-" + tenant, Prefix: netip.MustParsePrefix(prefix)}
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(map[string][]byte{row.key(): raw}); err != nil {
			t.Fatal(err)
		}
		return row
	}
	encoded := func() string {
		t.Helper()
		spec, err := r.buildIsolationSpec(cluster.View{}, control.ResourceProjection{}, true)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	before := encoded()
	a, b := put(1, "one", "198.18.0.0/29"), put(2, "two", "198.18.0.8/29")

	spec, err := r.buildIsolationSpec(cluster.View{}, control.ResourceProjection{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Bridges) != 2 {
		t.Fatal("bridges:", spec.Bridges)
	}
	for _, bridge := range spec.Bridges {
		want := a.Prefix
		if bridge.Tenant == "two" {
			want = b.Prefix
		}
		if !bridge.Managed || !bridge.Sealed || len(bridge.Network) != 1 || bridge.Network[0] != want {
			t.Fatalf("tenant %s: %+v", bridge.Tenant, bridge)
		}
	}
	if _, err := network.NormalizeIsolation(spec); err != nil {
		t.Fatal(err)
	}
	// Nothing of it is in what the nodes agree on.
	shared, err := r.buildIsolationSpec(cluster.View{}, control.ResourceProjection{}, false)
	if err != nil || len(shared.Bridges) != 0 || len(shared.Prefixes) != 0 {
		t.Fatal(shared, err)
	}

	join := func(job [32]byte, container string) error {
		return (&buildNetworks{r: r}).join(network.EngineAdmit{Key: network.BuildBridgeKey(job), ContainerName: "/" + container})
	}
	if err := join(a.Job, a.Container); err != nil {
		t.Fatal(err)
	}
	if err := join(a.Job, b.Container); err == nil {
		t.Fatal("another build's container joined", hex.EncodeToString(a.Job[:4]))
	}

	// With the builds gone the stored spec is what it was before the first
	// one, byte for byte: an older build reads it again.
	if !strings.Contains(encoded(), "Sealed") {
		t.Fatal("no sealed bridge while the builds run")
	}
	if err := db.Write(map[string][]byte{a.key(): nil, b.key(): nil}); err != nil {
		t.Fatal(err)
	}
	if after := encoded(); after != before || strings.Contains(after, "Sealed") {
		t.Fatalf("after the builds: %s, before: %s", after, before)
	}
}

// A build network that cannot be torn down stays on record. A record the
// isolation cannot take closes only its own tenant's side: the rest of this
// node's isolation is applied as before.
func TestBrokenBuildNetworkDoesNotStopTheIsolation(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{reports: db, Identity: id, owner: strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)}
	rows := map[string][]byte{}
	// Two tenants on one prefix cannot both be isolated.
	for job, tenant := range []string{"one", "two", "three"} {
		prefix := "198.18.0.0/29"
		if tenant == "three" {
			prefix = "198.18.0.16/29"
		}
		row := buildNetworkRecord{Schema: 1, Job: [32]byte{byte(job + 1)}, Tenant: tenant, Container: "build-" + tenant, Prefix: netip.MustParsePrefix(prefix)}
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		rows[row.key()] = raw
	}
	if err := db.Write(rows); err != nil {
		t.Fatal(err)
	}
	spec, err := r.buildIsolationSpec(cluster.View{}, control.ResourceProjection{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := network.NormalizeIsolation(spec); err != nil {
		t.Fatal("the isolation cannot be applied:", err)
	}
	if len(r.isolationFaults) == 0 {
		t.Fatal("no fault was reported")
	}
	kept := false
	for _, bridge := range spec.Bridges {
		kept = kept || bridge.Tenant == "three" && bridge.Sealed
	}
	if !kept {
		t.Fatalf("another tenant's build lost its row: %+v", spec.Bridges)
	}
}

// A record with content nothing can be built from is left out like one that
// cannot be read: the other builds keep their rows, and they are found and
// admitted as before.
func TestBadBuildRecordIsLeftOutAlone(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{reports: db, Identity: id, owner: strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)}
	good := buildNetworkRecord{Schema: 1, Job: [32]byte{1}, Tenant: "one", Container: "build-one", Prefix: netip.MustParsePrefix("198.18.0.0/29")}
	b := &buildNetworks{r: r}
	for i, spoil := range []func(*buildNetworkRecord){
		func(row *buildNetworkRecord) { row.Prefix = netip.MustParsePrefix("10.0.0.0/29") },
		func(row *buildNetworkRecord) { row.Prefix = netip.MustParsePrefix("198.18.1.0/24") },
		func(row *buildNetworkRecord) { row.Tenant = "" },
		func(row *buildNetworkRecord) { row.Container = "" },
	} {
		bad := buildNetworkRecord{Schema: 1, Job: [32]byte{byte(i + 2)}, Tenant: "two", Container: "build-two", Prefix: netip.MustParsePrefix("198.18.0.8/29")}
		spoil(&bad)
		rows := map[string][]byte{}
		for _, row := range []buildNetworkRecord{good, bad} {
			raw, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			rows[row.key()] = raw
		}
		if err := db.Write(rows); err != nil {
			t.Fatal(err)
		}
		spec, err := r.buildIsolationSpec(cluster.View{}, control.ResourceProjection{}, true)
		if err != nil || len(spec.Bridges) != 1 || spec.Bridges[0].Tenant != "one" {
			t.Fatal(i, spec.Bridges, err)
		}
		if _, ok, err := b.record(good.Job); !ok || err != nil {
			t.Fatal(i, "the good record:", ok, err)
		}
		if _, ok, err := b.record([32]byte{99}); ok || err != nil {
			t.Fatal(i, "a new build is stopped:", err)
		}
		if _, ok, err := b.record(bad.Job); ok || err == nil {
			t.Fatal(i, "the bad record's own build went on")
		}
		if err := b.join(network.EngineAdmit{Key: network.BuildBridgeKey(good.Job), ContainerName: "/" + good.Container}); err != nil {
			t.Fatal(i, err)
		}
		if err := db.Write(map[string][]byte{bad.key(): nil}); err != nil {
			t.Fatal(err)
		}
	}
}
