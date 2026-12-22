// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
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
	return adopt.Check{Node: [32]byte{1}, Subject: q.Native}, nil
}

func (f *fakeNew) Volume(a exportbundle.Adoption, ck adopt.Check) (string, string, error) {
	f.calls = append(f.calls, "adopt-volume "+a.OldID+" check="+ck.Subject)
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
	nb := importBundle(t, item("apps", "shop", false))
	if _, err := exportbundle.Import(context.Background(), importTarget{send: newFake()}, nb); err == nil || !strings.Contains(err.Error(), "apps") {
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
	if len(f.checks) != 1 || f.checks[0].Node != "jay1" || f.checks[0].Native != "native-1" || f.checks[0].Owner != "owner-1" || f.checks[0].ExportDigest == [32]byte{} {
		t.Fatalf("checks=%+v", f.checks)
	}
	if len(f.calls) != 1 || f.calls[0] != "adopt-volume v1 check=native-1" {
		t.Fatalf("calls=%v", f.calls)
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
