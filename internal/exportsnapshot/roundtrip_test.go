// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/exportsource"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// memTarget is a new cluster that keeps what it adopted.
type memTarget struct {
	have  map[string]map[string]exportbundle.Adopted
	order []string
	boxes int
}

func (m *memTarget) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	return m.have[kind], nil
}

func (m *memTarget) Adopt(_ context.Context, a exportbundle.Adoption) (string, error) {
	if m.have[a.Kind] == nil {
		m.have[a.Kind] = map[string]exportbundle.Adopted{}
	}
	id := "new-" + a.OldID
	m.have[a.Kind][a.OldID] = exportbundle.Adopted{NewID: id, Digest: a.Digest}
	m.order = append(m.order, a.Kind+"/"+a.OldID)
	if len(a.Sealed) > 0 {
		m.boxes++
	}
	return id, nil
}

// TestFixtureClusterRoundTrip exports a fixture holding one fact of every kind
// through the real converters where they are cheap to build, reads the bundle
// back as `cluster import --check` does, and imports it twice into a fake new
// cluster: the first run adopts every item in kind order, the second adopts
// nothing, and no secret value is on disk.
func TestFixtureClusterRoundTrip(t *testing.T) {
	spec := registry.Specification{Tenant: "shop", ID: "r1", Node: "jay1", Address: "10.0.0.1:5000", Authority: "reg.example.com", Enabled: true,
		Volume: volumes.Scope{Tenant: "shop", Registry: "r1", ID: "blobs"}}
	hosted, err := exportsource.HostedRegistries([]exportsource.HostedRegistry{{Spec: spec, Revision: 2}}, map[string]bool{spec.Volume.Key(): true})
	if err != nil {
		t.Fatal(err)
	}
	apps, _, err := exportsource.Apps([]exportsource.AppFact{{Tenant: "shop", App: "web", Revision: 3, Body: []byte("name: web\n")}})
	if err != nil {
		t.Fatal(err)
	}
	recs := map[string][]exportbundle.Record{"registries": hosted, "apps": apps}
	for _, k := range exportbundle.Kinds {
		if recs[k] == nil {
			rec := exportbundle.Record{OldID: k + "-1", OldRevision: 1, Data: []byte(`{"fixture":true}`)}
			if k == "secrets" || k == "user-credentials" {
				rec.HasSecret = true
			}
			recs[k] = []exportbundle.Record{rec}
		}
	}
	src := &fakeSrc{recs: recs}
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	rep, err := Run(context.Background(), src, fakeSeal{rev: 1}, Options{BundleID: "rt", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(src)})
	if err != nil || !rep.Written {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	filepath.Walk(out, func(p string, i os.FileInfo, _ error) error {
		if i != nil && i.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secretValue)) {
				t.Fatalf("plaintext secret in %s", p)
			}
		}
		return nil
	})
	b, m, err := exportbundle.Read(out)
	if err != nil || b.Check() != nil || len(m.Entries) != len(exportbundle.Kinds) {
		t.Fatalf("read: entries=%d err=%v check=%v", len(m.Entries), err, b.Check())
	}
	tgt := &memTarget{have: map[string]map[string]exportbundle.Adopted{}}
	steps, err := exportbundle.Import(context.Background(), tgt, b)
	if err != nil || len(steps) != len(exportbundle.Kinds) || len(tgt.order) != len(exportbundle.Kinds) || tgt.boxes != 2 {
		t.Fatalf("first import: steps=%d adopted=%d boxes=%d err=%v", len(steps), len(tgt.order), tgt.boxes, err)
	}
	pos := func(kind string) int {
		return slices.IndexFunc(tgt.order, func(s string) bool { return len(s) > len(kind) && s[:len(kind)+1] == kind+"/" })
	}
	if !(pos("volumes") < pos("registries") && pos("secrets") < pos("registries") && pos("registries") < pos("apps") && pos("tenants") < pos("users")) {
		t.Fatalf("adoption order = %v", tgt.order)
	}
	again, err := exportbundle.Import(context.Background(), tgt, b)
	if err != nil || len(tgt.order) != len(exportbundle.Kinds) {
		t.Fatalf("second import adopted again: order=%d err=%v", len(tgt.order), err)
	}
	for _, s := range again {
		if s.Action != "skip" {
			t.Fatalf("second import step %+v must skip", s)
		}
	}
}

func TestCheckListsEveryRefusedAppAndTheNotes(t *testing.T) {
	src := &checkSrc{fakeSrc: fixture(), ids: map[string]error{"apps": errors.New("the app t/a has no retained original document\nthe app t/b has no retained original document")}, notes: []string{"the standalone container record t/c is runtime state"}}
	pub, _, _ := exportseal.GenerateKey()
	rep, err := Run(context.Background(), src, fakeSeal{}, Options{BundleID: "c", Recipient: pub, Fingerprint: Fingerprint(pub), Check: true})
	if err == nil || len(rep.Problems) != 2 || !strings.Contains(rep.Problems[1], "t/b") || len(rep.Notes) != 1 || rep.Counts["domains"] != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
}

type checkSrc struct {
	*fakeSrc
	ids   map[string]error
	notes []string
}

func (c *checkSrc) IDs(ctx context.Context, k string) ([]string, error) {
	if err := c.ids[k]; err != nil {
		return nil, err
	}
	return c.fakeSrc.IDs(ctx, k)
}
func (c *checkSrc) Notes() []string { return c.notes }
