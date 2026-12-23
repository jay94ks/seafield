// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// fakeNew is a new cluster that applies adopt-* changes the way the reducers
// do: the same digest again is ADOPT_ALREADY, another digest ADOPT_EXISTS.
type fakeNew struct {
	have               map[string]map[string]exportbundle.Adopted
	calls              []string
	creds              []string
	starts             []string
	certReqs, certPuts []string
	checks             []api.AdoptCheckQuery
	checkErr           error
	oldRunning         bool            // the node answers the stop question with running
	missingRoot        map[string]bool // roots that do not exist on the node
	values             []string
	valueErr           error
	certCreated        uint64
	certCode           string
	certErr            error
	exist              map[string]bool // old IDs that exist under no adoption (the default root)
}

func newFake() *fakeNew {
	return &fakeNew{have: map[string]map[string]exportbundle.Adopted{}, exist: map[string]bool{}}
}

func (f *fakeNew) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	return f.have[kind], nil
}

func (f *fakeNew) AdoptApp(a exportbundle.Adoption) (string, string, error) {
	return f.Change(control.AdoptAppAction, a)
}

func (f *fakeNew) Change(action string, a exportbundle.Adoption) (string, string, error) {
	f.calls = append(f.calls, action+" "+a.OldID)
	if f.exist[a.OldID] {
		return control.AdoptExists, "exists", nil
	}
	if cur, ok := f.have[a.Kind][a.OldID]; ok {
		if cur.Digest == a.Digest {
			return control.AdoptAlready, "", nil
		}
		return control.AdoptExists, "exists", nil
	}
	if f.have[a.Kind] == nil {
		f.have[a.Kind] = map[string]exportbundle.Adopted{}
	}
	f.have[a.Kind][a.OldID] = exportbundle.Adopted{Digest: a.Digest, NewID: "new-" + a.OldID}
	return "", "", nil
}

func (f *fakeNew) Credential(_ context.Context, q api.AdoptCredentialQuery) (bool, error) {
	f.creds = append(f.creds, q.OldID)
	return false, nil
}

func (f *fakeNew) Certificate(_ context.Context, q api.AdoptCertificateQuery) (certstore.CertRecord, error) {
	f.certReqs = append(f.certReqs, q.Request)
	if f.certErr != nil {
		return certstore.CertRecord{}, f.certErr
	}
	return certstore.CertRecord{ID: 77, CreatedRevision: f.certCreated}, nil
}

func (f *fakeNew) PutCertificate(request string, rec certstore.CertRecord) (string, string, error) {
	f.certPuts = append(f.certPuts, request)
	return f.certCode, "why", nil
}

func (f *fakeNew) Check(_ context.Context, q api.AdoptCheckQuery) (adopt.Check, error) {
	f.checks = append(f.checks, q)
	if f.checkErr != nil {
		return adopt.Check{}, f.checkErr
	}
	if q.Stop() {
		if f.missingRoot[q.OldRoot] {
			return adopt.Check{Kind: adopt.KindOldClusterStop, Subject: q.OldRoot, Verdict: adopt.VerdictRefused, Reason: "absent: " + q.OldRoot + " does not exist"}, nil
		}
		if f.oldRunning {
			return adopt.Check{Kind: adopt.KindOldClusterStop, Subject: q.OldRoot, Verdict: adopt.VerdictRefused, Reason: "running: pid 1 holds the lock"}, nil
		}
		return adopt.Check{Kind: adopt.KindOldClusterStop, Subject: q.OldRoot, Verdict: adopt.VerdictOK}, nil
	}
	return adopt.Check{Node: [32]byte{1}, Subject: q.Native + q.FixedPath}, nil
}

func (f *fakeNew) Volume(a exportbundle.Adoption, ck adopt.Check, stopped *adopt.Check) (string, string, error) {
	f.calls = append(f.calls, "adopt-volume "+a.OldID+" check="+ck.Subject)
	if stopped != nil {
		f.calls[len(f.calls)-1] += " stopped=" + stopped.Subject
	}
	return "", "", nil
}

func (f *fakeNew) SecretValue(a exportbundle.Adoption, realm, object string, keys []string) error {
	f.values = append(f.values, realm+"/"+object+" "+strings.Join(keys, ","))
	return f.valueErr
}

func (f *fakeNew) Start(tenant, id string) (bool, error) {
	f.starts = append(f.starts, tenant+"/"+id)
	return true, nil
}

func importBundle(t *testing.T, items ...exportbundle.Item) exportbundle.Bundle {
	t.Helper()
	dir := t.TempDir() + "/b"
	if err := exportbundle.Write(dir, exportbundle.Bundle{ID: "b1", Items: items}); err != nil {
		t.Fatal(err)
	}
	b, _, err := exportbundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// hostedItem is a hosted registry whose old definition was running or not.
func hostedItem(id string, enabled bool) exportbundle.Item {
	return exportbundle.Item{Kind: "registries", OldID: "hosted/" + id, OldRevision: 1,
		Data: []byte(fmt.Sprintf(`{"Type":"hosted","Spec":{"Enabled":%t}}`, enabled))}
}

func item(kind, id string, sealed bool) exportbundle.Item {
	it := exportbundle.Item{Kind: kind, OldID: id, OldRevision: 1, Data: []byte(`{"a":1}`)}
	if sealed {
		it.Sealed = []byte("box")
	}
	return it
}

func TestImportAdoptsInKindOrderAndARepeatAdoptsNothing(t *testing.T) {
	b := importBundle(t, item("users", "u1", false), item("tenants", "shop", false), item("storage", "n1/data", false), item("networks", "shop/lan", false), item("user-credentials", "vault/x@1", true))
	f := newFake()
	tgt := importTarget{send: f}
	steps, err := exportbundle.Import(context.Background(), tgt, b)
	if err != nil || len(steps) != 5 {
		t.Fatalf("steps=%+v err=%v", steps, err)
	}
	want := []string{"adopt-tenant shop", "adopt-storage n1/data", "adopt-network shop/lan", "adopt-user u1"}
	if strings.Join(f.calls, ",") != strings.Join(want, ",") || len(f.creds) != 1 || f.creds[0] != "vault/x@1" {
		t.Fatalf("calls=%v creds=%v", f.calls, f.creds)
	}
	for _, s := range steps {
		if s.NewID == "" {
			t.Fatalf("no new ID: %+v", s)
		}
	}
	f.calls = nil
	again, err := exportbundle.Import(context.Background(), tgt, b)
	if err != nil || len(f.calls) != 0 {
		t.Fatalf("second import sent %v err=%v", f.calls, err)
	}
	for _, s := range again {
		// A credential has no adopted record to read, so it is sent again and
		// the cluster answers that it is there.
		if s.Kind != "user-credentials" && s.Action != "skip" {
			t.Fatalf("step %+v must skip", s)
		}
	}
}

func TestImportTreatsAlreadyAsSuccessAndStopsOnARefusalOrAnUnsupportedKind(t *testing.T) {
	b := importBundle(t, item("tenants", "shop", false))
	// The reducer says ADOPT_ALREADY although the read did not show it yet.
	tgt := importTarget{send: alreadyOnly{newFake()}}
	if _, err := exportbundle.Import(context.Background(), tgt, b); err != nil {
		t.Fatalf("ADOPT_ALREADY must be success: %v", err)
	}
	// Another refusal stops the import and names the code.
	if _, err := exportbundle.Import(context.Background(), importTarget{send: refuseWith{newFake(), control.AdoptCheckRefused}}, b); err == nil || !strings.Contains(err.Error(), control.AdoptCheckRefused) {
		t.Fatalf("err = %v", err)
	}
	// A kind without an adopt command stops there and says which.
	nb := importBundle(t, item("registries", "shop", false))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: newFake()}, nb); err == nil || !strings.Contains(err.Error(), "registries") {
		t.Fatalf("err = %v", err)
	}
}

func TestImportLeavesTheNodesDefaultStorageRootAlone(t *testing.T) {
	b := importBundle(t, item("storage", "n1/default", false))
	f := newFake()
	f.exist["n1/default"] = true
	var warned []string
	steps, err := exportbundle.Import(context.Background(), importTarget{send: f, warn: func(w string) { warned = append(warned, w) }}, b)
	if err != nil || len(warned) != 1 || !strings.Contains(warned[0], "n1/default") || len(steps) != 1 {
		t.Fatalf("steps=%+v warned=%v err=%v", steps, warned, err)
	}
}

func TestOnlyKindsLeaveTheRestAloneAndAreNotReportedAsExtra(t *testing.T) {
	b := importBundle(t, item("tenants", "shop", false), item("users", "u1", false))
	f := newFake()
	// The cluster already holds a user the bundle does not carry: with --only
	// tenants that must not matter.
	f.have["users"] = map[string]exportbundle.Adopted{"other": {Digest: "x", NewID: "other"}}
	tgt := importTarget{send: f, only: []string{"tenants"}}
	if _, err := exportbundle.Import(context.Background(), tgt, keepKinds(b, []string{"tenants"})); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-tenant shop" {
		t.Fatalf("calls = %v", f.calls)
	}
}

type alreadyOnly struct{ *fakeNew }

func (a alreadyOnly) Adopted(context.Context, string) (map[string]exportbundle.Adopted, error) {
	return nil, nil
}
func (alreadyOnly) AdoptApp(exportbundle.Adoption) (string, string, error) {
	return control.AdoptAlready, "", nil
}
func (alreadyOnly) Change(string, exportbundle.Adoption) (string, string, error) {
	return control.AdoptAlready, "", nil
}

type refuseWith struct {
	*fakeNew
	code string
}

func (refuseWith) Adopted(context.Context, string) (map[string]exportbundle.Adopted, error) {
	return nil, nil
}
func (r refuseWith) AdoptApp(exportbundle.Adoption) (string, string, error) {
	return r.code, "why", nil
}
func (r refuseWith) Change(string, exportbundle.Adoption) (string, string, error) {
	return r.code, "why", nil
}
func (refuseWith) Credential(context.Context, api.AdoptCredentialQuery) (bool, error) {
	return false, nil
}

func (alreadyOnly) Start(string, string) (bool, error) { return true, nil }
func (refuseWith) Start(string, string) (bool, error)  { return true, nil }

func TestHostedRegistryIsStartedAfterItIsAdopted(t *testing.T) {
	f := newFake()
	b := importBundle(t, hostedItem("shop/r1", true))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-registry hosted/shop/r1" || len(f.starts) != 1 || f.starts[0] != "shop/r1" {
		t.Fatalf("calls=%v starts=%v", f.calls, f.starts)
	}
}

func TestAnExternalRegistryIsADefinitionOnlyAndIsNeverStarted(t *testing.T) {
	f := newFake()
	b := importBundle(t, item("registries", "external/shop/hub", false))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-external-registry external/shop/hub" || len(f.starts) != 0 {
		t.Fatalf("calls=%v starts=%v", f.calls, f.starts)
	}
	// An unknown registry type is refused by name.
	bad := importBundle(t, item("registries", "docker/x", false))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: newFake()}, bad); err == nil || !strings.Contains(err.Error(), "registries") {
		t.Fatalf("err = %v", err)
	}
}

func TestAStartThatFindsTheRegistryMovedIsOnlyAWarning(t *testing.T) {
	b := importBundle(t, hostedItem("shop/r1", true))
	var warned []string
	_, err := exportbundle.Import(context.Background(), importTarget{send: movedOn{newFake()}, warn: func(w string) { warned = append(warned, w) }}, b)
	if err != nil || len(warned) != 1 || !strings.Contains(warned[0], "hosted/shop/r1") {
		t.Fatalf("err=%v warned=%v", err, warned)
	}
}

func TestGroupsAreAdoptedByAdoptGroup(t *testing.T) {
	b := importBundle(t, item("group", "realm/root", false))
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil || len(f.calls) != 1 || f.calls[0] != "adopt-group realm/root" {
		t.Fatalf("calls=%v err=%v", f.calls, err)
	}
}

type movedOn struct{ *fakeNew }

func (movedOn) Start(string, string) (bool, error) { return false, nil }

func TestARegistryThatWasStoppedStaysStopped(t *testing.T) {
	f := newFake()
	var warned []string
	b := importBundle(t, hostedItem("shop/off", false))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f, warn: func(w string) { warned = append(warned, w) }}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || len(f.starts) != 0 || len(warned) != 1 || !strings.Contains(warned[0], "hosted/shop/off") || !strings.Contains(warned[0], "stopped") {
		t.Fatalf("calls=%v starts=%v warned=%v", f.calls, f.starts, warned)
	}
}

type unjoined struct{ *fakeNew }

func (unjoined) Change(string, exportbundle.Adoption) (string, string, error) {
	return control.AdoptCheckRefused, "the node jay1 is cordoned", nil
}

func TestNodesAreAdoptedByAdoptNode(t *testing.T) {
	b := importBundle(t, item("nodes", "jay1", false))
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil || len(f.calls) != 1 || f.calls[0] != "adopt-node jay1" {
		t.Fatalf("calls=%v err=%v", f.calls, err)
	}
}

func TestANodeThatHasNotJoinedStopsTheImportWithTheWayOut(t *testing.T) {
	b := importBundle(t, item("nodes", "jay1", false))
	_, err := exportbundle.Import(context.Background(), importTarget{send: unjoined{newFake()}}, b)
	if err == nil || !strings.Contains(err.Error(), "refused adopting the node jay1: the node jay1 is cordoned") || !strings.Contains(err.Error(), "run the import again") || !strings.Contains(err.Error(), "is cordoned") {
		t.Fatalf("err=%v", err)
	}
}

func TestACertificateIsPreparedByTheLeaderThenCommittedUnderTheSameRequest(t *testing.T) {
	b := importBundle(t, item("certs", "fp1", true))
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.certReqs) != 1 || len(f.certPuts) != 1 || f.certReqs[0] == "" || f.certReqs[0] != f.certPuts[0] {
		t.Fatalf("reqs=%v puts=%v", f.certReqs, f.certPuts)
	}
}

func TestACertificateAlreadyCommittedIsNotSubmittedAgain(t *testing.T) {
	b := importBundle(t, item("certs", "fp1", true))
	f := newFake()
	f.certCreated = 5
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil || len(f.certPuts) != 0 {
		t.Fatalf("puts=%v err=%v", f.certPuts, err)
	}
}

func TestACertificateRefusalStopsTheImportAndNamesIt(t *testing.T) {
	b := importBundle(t, item("certs", "fp1", true))
	f := newFake()
	f.certErr = errors.New("conflict")
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err == nil || !strings.Contains(err.Error(), "fp1") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("err=%v", err)
	}
	f = newFake()
	f.certCode = "SOME_CODE"
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err == nil || !strings.Contains(err.Error(), "SOME_CODE") {
		t.Fatalf("err=%v", err)
	}
}

func TestACertificateIsNamedByTheIDTheCertificateCommandsShow(t *testing.T) {
	f := newFake()
	got, err := importTarget{send: f}.Adopt(context.Background(), exportbundle.Adoption{Kind: "certs", OldID: "fp1", Data: []byte(`{}`), Sealed: []byte("box")})
	if err != nil || got != certstore.CertID(77).String() || len(got) != 16 {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func volumeItem(node string) exportbundle.Item {
	return exportbundle.Item{Kind: "volumes", OldID: "v1", OldRevision: 1,
		Data: []byte(`{"Tenant":"shop","App":"web","ID":"data","Node":"` + node + `","Native":"native-1","Owner":"owner-1"}`)}
}

func TestAVolumeIsAdoptedWithTheOwnerNodesCheck(t *testing.T) {
	b := importBundle(t, volumeItem("jay1"))
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.checks) != 2 || f.checks[0].Node != "jay1" || f.checks[0].Native != "native-1" || f.checks[0].Owner != "owner-1" || f.checks[0].ExportDigest == [32]byte{} || !f.checks[1].Stop() {
		t.Fatalf("checks=%+v", f.checks)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-volume v1 check=native-1 stopped=/var/lib/sfc" {
		t.Fatalf("calls=%v", f.calls)
	}
}

// A volume is adopted only with the node's proof that the old cluster is
// stopped on it, asked for before the adopt is sent and carried in it. The
// importer names where the old cluster lives (an exported item cannot), by
// default the package install's root. A running old cluster stops the import
// with the node's own word and the way out, and nothing is sent.
func TestAVolumeNeedsTheOldClusterStopped(t *testing.T) {
	it := exportbundle.Item{Kind: "volumes", OldID: "v1", OldRevision: 1,
		Data: []byte(`{"Tenant":"shop","App":"web","ID":"data","Node":"jay1","Native":"native-1","Owner":"owner-1"}`)}
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, importBundle(t, it)); err != nil {
		t.Fatal(err)
	}
	if len(f.checks) != 2 || !f.checks[1].Stop() || f.checks[1].OldRoot != "/var/lib/sfc" || len(f.checks[1].OldSockets) != 1 || f.checks[1].OldSockets[0] != "/run/sfc/mgmt.sock" || f.checks[1].Node != "jay1" || f.checks[1].ExportDigest == [32]byte{} {
		t.Fatalf("checks=%+v", f.checks)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-volume v1 check=native-1 stopped=/var/lib/sfc" {
		t.Fatalf("calls=%v", f.calls)
	}
	// The operator moved the old state aside on jay1 and named it.
	h := newFake()
	old := oldCluster{Root: "/var/lib/sfc-x", Roots: map[string]string{"jay1": "/mnt/old/sfc"}, Sockets: []string{"/run/old.sock"}}
	if _, err := exportbundle.Import(context.Background(), importTarget{send: h, old: old}, importBundle(t, it)); err != nil || h.checks[1].OldRoot != "/mnt/old/sfc" || h.checks[1].OldSockets[0] != "/run/old.sock" || h.calls[0] != "adopt-volume v1 check=native-1 stopped=/mnt/old/sfc" {
		t.Fatalf("err=%v checks=%+v calls=%v", err, h.checks, h.calls)
	}
	g := newFake()
	g.oldRunning = true
	_, err := exportbundle.Import(context.Background(), importTarget{send: g}, importBundle(t, it))
	if err == nil || !strings.Contains(err.Error(), "not confirmed stopped") || !strings.Contains(err.Error(), "running") || !strings.Contains(err.Error(), "stop it") || len(g.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, g.calls)
	}
}

func TestAVolumeWhoseNodeCannotBeAskedStopsWithTheWayOut(t *testing.T) {
	b := importBundle(t, volumeItem("jay1"))
	f := newFake()
	f.checkErr = errors.New("unavailable")
	_, err := exportbundle.Import(context.Background(), importTarget{send: f}, b)
	if err == nil || !strings.Contains(err.Error(), "jay1") || !strings.Contains(err.Error(), "member of the new cluster") || len(f.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, f.calls)
	}
}

func secretItem(sealed bool, ref bool) exportbundle.Item {
	data := `{"Realm":"shop","ID":"db","Kind":"secret","Keys":["password","user"]}`
	if ref {
		data = `{"Realm":"shop","ID":"db","Kind":"secret","Reference":{"Profile":"p","Object":"o"}}`
	}
	it := exportbundle.Item{Kind: "secrets", OldID: "shop/db", OldRevision: 1, Data: []byte(data)}
	if sealed {
		it.Sealed = []byte("box")
	}
	return it
}

func TestABuiltinSecretGetsItsValueWrittenAndAReferencedOneDoesNot(t *testing.T) {
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, importBundle(t, secretItem(true, false))); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-secret shop/db" || len(f.values) != 1 || f.values[0] != "shop/db password,user" {
		t.Fatalf("calls=%v values=%v", f.calls, f.values)
	}
	g := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: g}, importBundle(t, secretItem(false, true))); err != nil || len(g.values) != 0 {
		t.Fatalf("values=%v err=%v", g.values, err)
	}
}

func TestASecretIsAdoptedAgainOnARerunSoItsValueWriteContinues(t *testing.T) {
	b := importBundle(t, secretItem(true, false))
	f := newFake()
	f.valueErr = errors.New("voter unreachable")
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err == nil || !strings.Contains(err.Error(), "run the import again") {
		t.Fatalf("err=%v", err)
	}
	f.valueErr = nil
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, b); err != nil {
		t.Fatal(err)
	}
	if len(f.values) != 2 || len(f.calls) != 2 {
		t.Fatalf("values=%v calls=%v", f.values, f.calls)
	}
}

func TestTheSecretWriteIDIsFixedByTheItemAndValid(t *testing.T) {
	a := exportbundle.Adoption{Digest: strings.Repeat("ab", 32)}
	if id := secretWriteID(a); id != secretWriteID(a) || !lifecycle.ValidID(id) {
		t.Fatalf("id=%q", id)
	}
}

// A "volumes" item as the 0.1.2.x exporter writes it (testdata/volume-0.1.2.json,
// every field of its VolumeData set) is read by this line's importer without a
// field dropped, and adopted with the stop proof of the old root the operator
// named for that node. A field that one line adds or renames breaks the build
// here, not the migration.
func TestAVolumeFromThe012LineKeepsEveryFieldAndNeedsTheNamedRootStopped(t *testing.T) {
	raw, err := os.ReadFile("testdata/volume-0.1.2.json")
	if err != nil {
		t.Fatal(err)
	}
	var d control.VolumeAdoptionData
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("the exporter's volume data has a field this line does not read: %v", err)
	}
	if d.Node != "jay1" || d.Native != "sfc-shop-web-data" || d.Owner != "c0ffee-aa11" || !d.Fixed || d.FixedRoot != "disk1" || d.FixedPath != "web/data" || !d.Retain || d.CapacityBytes != 1<<30 || d.UID != 1000 || d.GID != 1001 || d.Mode != 0o755 || d.Registry != "reg" || d.Images != "img" {
		t.Fatalf("data = %+v", d)
	}
	it := exportbundle.Item{Kind: "volumes", OldID: "shop/web/data", OldRevision: 3, Data: raw}
	old := oldCluster{Roots: map[string]string{"jay1": "/mnt/old/sfc"}, Sockets: []string{"/run/old.sock"}}
	f := newFake()
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f, old: old}, importBundle(t, it)); err != nil {
		t.Fatal(err)
	}
	if len(f.checks) != 2 || f.checks[0].FixedRoot != "disk1" || f.checks[0].FixedPath != "web/data" || f.checks[1].OldRoot != "/mnt/old/sfc" || f.checks[1].Node != "jay1" ||
		len(f.calls) != 1 || f.calls[0] != "adopt-volume shop/web/data check=web/data stopped=/mnt/old/sfc" {
		t.Fatalf("checks=%+v calls=%v", f.checks, f.calls)
	}
	// The same item with the old cluster still running adopts nothing.
	g := newFake()
	g.oldRunning = true
	if _, err := exportbundle.Import(context.Background(), importTarget{send: g, old: old}, importBundle(t, it)); err == nil || len(g.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, g.calls)
	}
}

// A fixed directory is asked about by its storage root and path, not by an
// engine volume; a server's cluster image store is left to its new server.
func TestAFixedVolumeIsAskedByDirectoryAndAnImageStoreIsSkipped(t *testing.T) {
	fixed := exportbundle.Item{Kind: "volumes", OldID: "shop/db", OldRevision: 1,
		Data: []byte(`{"Tenant":"shop","ID":"db","Node":"jay1","Native":"native-1","Fixed":true,"FixedRoot":"hdd","FixedPath":"/mnt/hdd/db"}`)}
	images := exportbundle.Item{Kind: "volumes", OldID: "@cluster/@images/jay1/blobs", OldRevision: 1,
		Data: []byte(`{"ID":"blobs","Images":"jay1","Node":"jay1","Native":"sfc-images-1","Owner":"o"}`)}
	f := newFake()
	var warned []string
	target := importTarget{send: f, warn: func(s string) { warned = append(warned, s) }}
	if _, err := exportbundle.Import(context.Background(), target, importBundle(t, fixed, images)); err != nil {
		t.Fatal(err)
	}
	if len(f.checks) != 2 || f.checks[0].FixedRoot != "hdd" || f.checks[0].FixedPath != "/mnt/hdd/db" || f.checks[0].Native != "" || !f.checks[1].Stop() {
		t.Fatalf("checks=%+v", f.checks)
	}
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "adopt-volume shop/db ") {
		t.Fatalf("calls=%v", f.calls)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "image store") {
		t.Fatalf("warnings=%v", warned)
	}
}

// The import says what it leaves to the person: hosts under no domain of the
// bundle, apps that were running and services with no server.
func TestAppReport(t *testing.T) {
	doc := "name: web\nservices:\n  api:\n    image: docker.io/library/php:8\nx-sfc:\n  ingress:\n    - {node: n, host: api.covered.test, service: api, port: 80}\n    - {node: n, host: other.example, service: api, port: 80}\n"
	var cd control.AppAdoptedCD
	cd.Policy.Source.Credential = "deploy-key"
	cd.Approvers = []string{"gone"}
	user, err := json.Marshal(access.UserAdoption{ID: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(control.AppAdoptionData{Tenant: "t", App: "web", Document: doc, CD: &cd})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	appReport(&out, exportbundle.Bundle{Items: []exportbundle.Item{{Kind: "domains", OldID: "covered.test"}, {Kind: "users", OldID: "gone", Data: user}, {Kind: "apps", OldID: "t/web", Data: data}}})
	for _, want := range []string{"other.example (app t/web)", "apps that were running", "t/deploy-key (apps t/web)", "gone (app t/web)", "sfcli app up --tenant t web", "t/web: api"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "api.covered.test") {
		t.Fatalf("a covered host is listed:\n%s", out.String())
	}
}

// "app up" is printed only for apps it can start.
func TestAppReportStartsAppsWithKeptFieldsAndServices(t *testing.T) {
	doc := "name: web\nservices:\n  api:\n    image: docker.io/library/php:8\n    x-sfc: {node: n}\n"
	item := func(app string, d control.AppAdoptionData) exportbundle.Item {
		d.Tenant, d.App, d.Document = "t", app, doc
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return exportbundle.Item{Kind: "apps", OldID: "t/" + app, Data: data}
	}
	var out strings.Builder
	appReport(&out, exportbundle.Bundle{Items: []exportbundle.Item{
		item("web", control.AppAdoptionData{}),
		item("over", control.AppAdoptionData{Overlays: []deployment.AppFieldOverlay{{Path: []string{"services", "api", "environment", "A"}, Value: []byte(`"b"`), Revision: 1, Actor: "admin"}}}),
		item("local", control.AppAdoptionData{LocalDocument: "services:\n  extra:\n    image: docker.io/library/php:8\n    x-sfc: {node: n}\n"}),
		item("cd", control.AppAdoptionData{CD: &control.AppAdoptedCD{}, LocalDocument: "services:\n  extra:\n    image: docker.io/library/php:8\n    x-sfc: {node: n}\n"}),
	}})
	_, line, found := strings.Cut(out.String(), "sfcli app up --tenant t ")
	line, _, _ = strings.Cut(line, "\n")
	if !found || !slices.Equal(slices.Sorted(slices.Values(strings.Fields(line))), []string{"cd", "local", "over", "web"}) || strings.Contains(out.String(), "cannot start") {
		t.Fatalf("report:\n%s", out.String())
	}
}

func TestUpStarts(t *testing.T) {
	for status, want := range map[string]struct{ start, refused bool }{
		"down": {true, false}, "failed": {true, false}, "closed": {true, false},
		"succeeded": {false, false}, "planned": {false, false}, "applying": {false, false}, "verifying": {false, false},
		"going down": {false, true}, "stopping": {false, true}, "paused": {false, true}, "unknown": {false, true},
	} {
		start, err := upStarts(status)
		if start != want.start || (err != nil) != want.refused {
			t.Fatal(status, start, err)
		}
	}
}
