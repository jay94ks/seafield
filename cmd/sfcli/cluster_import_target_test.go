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
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"maps"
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
	// phase and noted are the standby record; notes counts what was sent.
	phase              string
	noted              control.StandbyImports
	notes              []string
	have               map[string]map[string]exportbundle.Adopted
	calls              []string
	boxesInCommands    int
	boxesInValues      int
	creds              []string
	starts             []string
	certReqs, certPuts []string
	checks             []api.AdoptCheckQuery
	checkErr           error
	standby            bool            // the node is in standby
	oldRunning         bool            // the node answers the stop question with running
	missingRoot        map[string]bool // roots that do not exist on the node
	values             []string
	valueErr           error
	certCreated        uint64
	certCode           string
	certErr            error
	exist              map[string]bool // old IDs that exist under no adoption (the default root)
	certDestroys       []string
	self               string
	unpublished        map[string]bool // adopted secrets whose value is not written yet
	pending            map[string]exportbundle.Adoption
	revisions          []uint64 // the OldRevision each value write carried
	order              []string // commands and value writes, in the order they were sent
}

func newFake() *fakeNew {
	return &fakeNew{have: map[string]map[string]exportbundle.Adopted{}, exist: map[string]bool{}}
}

func (f *fakeNew) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	if kind != "secrets" {
		return f.have[kind], nil
	}
	// The vault lists a secret only once its value is published.
	out := map[string]exportbundle.Adopted{}
	for id, a := range f.have[kind] {
		if !f.unpublished[id] {
			out[id] = a
		}
	}
	return out, nil
}

func (f *fakeNew) AdoptApp(a exportbundle.Adoption) (string, string, error) {
	return f.Change(control.AdoptAppAction, a)
}

func (f *fakeNew) Change(action string, a exportbundle.Adoption) (string, string, error) {
	f.calls = append(f.calls, action+" "+a.OldID)
	f.order = append(f.order, "command "+a.Kind+"/"+a.OldID)
	f.boxesInCommands += len(a.Boxes)
	if f.exist[a.OldID] {
		return control.AdoptExists, "exists", nil
	}
	if cur, ok := f.have[a.Kind][a.OldID]; ok {
		if a.Replaces == cur.Digest && len(a.Data) == 0 {
			delete(f.have[a.Kind], a.OldID)
			return "", "", nil
		}
		if cur.Digest == a.Digest {
			return control.AdoptAlready, "", nil
		}
		if a.Replaces == cur.Digest && len(a.Data) > 0 {
			f.have[a.Kind][a.OldID] = exportbundle.Adopted{Digest: a.Digest, NewID: cur.NewID}
			return "", "", nil
		}
		return control.AdoptExists, "exists", nil
	}
	if f.have[a.Kind] == nil {
		f.have[a.Kind] = map[string]exportbundle.Adopted{}
	}
	f.have[a.Kind][a.OldID] = exportbundle.Adopted{Digest: a.Digest, NewID: "new-" + a.OldID}
	if a.Kind == "secrets" {
		if f.unpublished == nil {
			f.unpublished = map[string]bool{}
		}
		f.unpublished[a.OldID] = true
	}
	return "", "", nil
}

func (f *fakeNew) Credential(_ context.Context, q api.AdoptCredentialQuery) (bool, error) {
	already := slices.Contains(f.creds, q.OldID) // a stored reference is never written again
	f.creds = append(f.creds, q.OldID)
	return already, nil
}

func (f *fakeNew) Certificate(_ context.Context, q api.AdoptCertificateQuery) (certstore.CertRecord, error) {
	f.certReqs = append(f.certReqs, q.Request)
	if f.certErr != nil {
		return certstore.CertRecord{}, f.certErr
	}
	if f.pending == nil {
		f.pending = map[string]exportbundle.Adoption{}
	}
	f.pending[q.Request] = q.Adoption
	return certstore.CertRecord{ID: certstore.CertID(76 + len(f.certReqs)), CreatedRevision: f.certCreated}, nil
}

func (f *fakeNew) PutCertificate(request string, rec certstore.CertRecord) (string, string, error) {
	f.certPuts = append(f.certPuts, request)
	// The real sender records the change under this id before it sends it.
	if !cli.ValidID(request) {
		return "", "", errors.New("not an operation id: " + request)
	}
	if a, ok := f.pending[request]; ok && f.certCode == "" {
		if f.have["certs"] == nil {
			f.have["certs"] = map[string]exportbundle.Adopted{}
		}
		f.have["certs"][a.OldID] = exportbundle.Adopted{Digest: a.Digest, NewID: rec.ID.String()}
	}
	return f.certCode, "why", nil
}

func (f *fakeNew) Self() string { return f.self }

func (f *fakeNew) Standby(context.Context) (string, control.StandbyImports, error) {
	return f.phase, f.noted, nil
}

// NoteImport is the record's rules (control.reduceStandbyNote) in short: only
// while waiting, the same bundle again is ADOPT_ALREADY, an older one refused.
func (f *fakeNew) NoteImport(id string, index uint64) (string, string, error) {
	f.notes = append(f.notes, id)
	switch {
	case f.phase != control.StandbyWaiting:
		return "refused", "not waiting", nil
	case f.noted.Last == id:
		return control.AdoptAlready, "", nil
	case f.noted.Last != "" && index < f.noted.LastIndex:
		return "refused", "older than the bundle imported last", nil
	}
	if f.noted.First == "" {
		f.noted.First = id
	}
	f.noted.Last, f.noted.LastIndex = id, index
	return "", "", nil
}

func (f *fakeNew) DestroyCertificate(request, id string) (string, string, error) {
	f.certDestroys = append(f.certDestroys, id)
	for old, a := range f.have["certs"] {
		if a.NewID == id {
			delete(f.have["certs"], old)
		}
	}
	return "", "", nil
}

func (f *fakeNew) Check(_ context.Context, q api.AdoptCheckQuery) (adopt.Check, error) {
	f.checks = append(f.checks, q)
	if f.checkErr != nil {
		return adopt.Check{}, f.checkErr
	}
	if f.standby {
		return adopt.Check{Verdict: adopt.VerdictRefused, Reason: adopt.ReasonStandby + ": until the switch"}, nil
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

func (f *fakeNew) Build(_ context.Context, a exportbundle.Adoption) (string, string, error) {
	return f.Change(a.Kind, a)
}

func (f *fakeNew) Volume(a exportbundle.Adoption, ck adopt.Check, stopped *adopt.Check) (string, string, error) {
	f.calls = append(f.calls, "adopt-volume "+a.OldID+" check="+ck.Subject)
	if stopped != nil {
		f.calls[len(f.calls)-1] += " stopped=" + stopped.Subject
	}
	return "", "", nil
}

func (f *fakeNew) SecretValue(a exportbundle.Adoption, realm, object string, keys []string) error {
	f.boxesInValues += len(a.Boxes)
	f.order = append(f.order, "value "+a.OldID)
	f.revisions = append(f.revisions, a.OldRevision)
	f.values = append(f.values, realm+"/"+object+" "+strings.Join(keys, ","))
	if f.valueErr == nil {
		delete(f.unpublished, a.OldID)
	}
	return f.valueErr
}

func (f *fakeNew) Start(tenant, id string) (bool, error) {
	f.starts = append(f.starts, tenant+"/"+id)
	return true, nil
}

func importBundle(t *testing.T, items ...exportbundle.Item) exportbundle.Bundle {
	t.Helper()
	dir := t.TempDir() + "/b"
	if err := exportbundle.Write(dir, exportbundle.Bundle{ID: "b1", ImportCluster: [32]byte{9}, ImportEpoch: 2, Items: items}); err != nil {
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
		it.Boxes = []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box")}}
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
	got, err := importTarget{send: f}.Adopt(context.Background(), exportbundle.Adoption{Kind: "certs", OldID: "fp1", Data: []byte(`{}`), Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box")}}})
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
		it.Boxes = []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box")}}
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
	// The sealed boxes go to the voters with the value write and are not in
	// the Raft command.
	if f.boxesInCommands != 0 || f.boxesInValues != 1 {
		t.Fatalf("boxes in the command: %d, in the value write: %d", f.boxesInCommands, f.boxesInValues)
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

// sealedItems is a certificate, a secret and a credential as one export gives
// them: every export seals anew (other box bytes), the tag follows the value.
func sealedItems(box string, secretTag string) []exportbundle.Item {
	mk := func(kind, id, data, tag string) exportbundle.Item {
		return exportbundle.Item{Kind: kind, OldID: id, OldRevision: 1, Data: []byte(data), Tag: tag,
			Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte(box + kind)}}}
	}
	return []exportbundle.Item{
		mk("certs", "c1", `{"domain":"example.org"}`, strings.Repeat("a", exportbundle.TagSize)),
		mk("secrets", "shop/db", `{"realm":"shop","id":"db","kind":"secret"}`, secretTag),
		mk("user-credentials", "vault/builtin/system/credentials/x@1", `{"UserID":"u1","CredentialID":"p","Method":"password"}`, strings.Repeat("c", exportbundle.TagSize)),
	}
}

// The real client over a fake sender: a second import of an unchanged bundle,
// exported anew, sends no command, writes no value and no certificate.
func TestASecondImportOfAnUnchangedSealedBundleSendsNothing(t *testing.T) {
	tag := strings.Repeat("b", exportbundle.TagSize)
	f := newFake()
	tgt := importTarget{send: f}
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("one-", tag)...)); err != nil {
		t.Fatal(err)
	}
	if len(f.values) != 1 || len(f.certPuts) != 1 {
		t.Fatalf("first import: values=%v certs=%v", f.values, f.certPuts)
	}
	calls, values, puts, reqs := len(f.calls), len(f.values), len(f.certPuts), len(f.certReqs)
	steps, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("two-", tag)...))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != calls || len(f.values) != values || len(f.certPuts) != puts || len(f.certReqs) != reqs {
		t.Fatalf("second import sent: calls %v, values %v, cert requests %d", f.calls[calls:], f.values[values:], len(f.certReqs)-reqs)
	}
	for _, s := range steps {
		if s.Kind != "user-credentials" && s.Action != "skip" {
			t.Fatalf("step %+v must skip", s)
		}
	}
}

// A secret whose value changed is replaced by the second import: its value is
// written first (under the write the new digest names), the record moves last,
// and a run again of the same bundle sends nothing.
func TestAChangedSecretIsReplacedValueFirst(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("one-", strings.Repeat("b", exportbundle.TagSize))...)); err != nil {
		t.Fatal(err)
	}
	f.order = nil
	later := importBundle(t, sealedItems("two-", strings.Repeat("d", exportbundle.TagSize))...)
	if _, err := exportbundle.Import(context.Background(), tgt, later); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.order, []string{"value shop/db", "command secrets/shop/db"}) {
		t.Fatalf("the value has to be written before the record moves: %v", f.order)
	}
	if f.revisions[len(f.revisions)-1] != 1 {
		t.Fatalf("the replacing value did not carry its export revision: %v", f.revisions)
	}
	if f.boxesInCommands != 0 {
		t.Fatal("a sealed box went into a command")
	}
	f.order = nil
	if _, err := exportbundle.Import(context.Background(), tgt, later); err != nil || len(f.order) != 0 {
		t.Fatalf("the same bundle again sent %v (%v)", f.order, err)
	}
}

// A secret the later export no longer carries is taken away by its record, with
// no value write.
func TestAGoneSecretIsRemovedWithoutAValueWrite(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	tag := strings.Repeat("b", exportbundle.TagSize)
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("one-", tag)...)); err != nil {
		t.Fatal(err)
	}
	f.order = nil
	items := sealedItems("two-", tag)
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, items[:1]...)); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.order, "command secrets/shop/db") || slices.Contains(f.order, "value shop/db") {
		t.Fatalf("the removal: %v", f.order)
	}
	if _, ok := f.have["secrets"]["shop/db"]; ok {
		t.Fatal("the secret stayed adopted")
	}
}

// A refusal of the value write (a value somebody changed here) stops the import
// and names the secret; the record is not moved.
func TestAChangedSecretTheVaultRefusesStopsTheImportByName(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("one-", strings.Repeat("b", exportbundle.TagSize))...)); err != nil {
		t.Fatal(err)
	}
	f.order = nil
	f.valueErr = errors.New("the secret was changed in this cluster since it was adopted")
	_, err := exportbundle.Import(context.Background(), tgt, importBundle(t, sealedItems("two-", strings.Repeat("d", exportbundle.TagSize))...))
	if err == nil || !strings.Contains(err.Error(), "shop/db") || slices.Contains(f.order, "command secrets/shop/db") {
		t.Fatalf("err = %v, sent %v", err, f.order)
	}
}

// A secret adopted by an import that broke off before its value was written is
// not listed: the same run adopts it again (already) and writes the value.
func TestABrokenOffSecretIsContinuedByTheSameBundle(t *testing.T) {
	tag := strings.Repeat("b", exportbundle.TagSize)
	f := newFake()
	f.valueErr = errors.New("no voter answered")
	tgt := importTarget{send: f}
	b := importBundle(t, sealedItems("one-", tag)...)
	if _, err := exportbundle.Import(context.Background(), tgt, b); err == nil {
		t.Fatal("the failed value write did not stop the import")
	}
	f.valueErr = nil
	if _, err := exportbundle.Import(context.Background(), tgt, b); err != nil {
		t.Fatalf("the same bundle could not be continued: %v", err)
	}
	if len(f.values) != 2 || f.unpublished["shop/db"] {
		t.Fatalf("values = %v, unpublished = %v", f.values, f.unpublished)
	}
	calls := len(f.calls)
	if _, err := exportbundle.Import(context.Background(), tgt, b); err != nil || len(f.calls) != calls || len(f.values) != 2 {
		t.Fatalf("a finished import was not skipped: %v %v", err, f.calls[calls:])
	}
}

// An untagged secret adopted from another export is refused by name.
func TestAnUntaggedSecretAdoptedFromAnotherExportIsRefusedByName(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	first := sealedItems("one-", "")
	for i := range first {
		first[i].Tag = ""
	}
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, first...)); err != nil {
		t.Fatal(err)
	}
	second := sealedItems("two-", "")
	for i := range second {
		second[i].Tag = ""
	}
	_, err := exportbundle.Import(context.Background(), tgt, importBundle(t, second...))
	if err == nil || !strings.Contains(err.Error(), "without content tags") {
		t.Fatalf("err = %v", err)
	}
}

func (f *fakeNew) SystemRange(context.Context, api.AdoptCheckQuery) ([]string, error) {
	return nil, nil
}

func (f *fakeNew) Images(_ context.Context, q api.AdoptCheckQuery) ([]api.ImageHeld, error) {
	var out []api.ImageHeld
	for range q.Images {
		out = append(out, api.ImageHeld{Present: true})
	}
	return out, nil
}

// A later export without an adopted app takes its record back and asks no
// node about it.
func TestImportTakesBackAnAppALaterExportDoesNotHave(t *testing.T) {
	f := newFake()
	f.have["apps"] = map[string]exportbundle.Adopted{"shop/web": {Digest: "was", NewID: "shop/web"}}
	if _, err := exportbundle.Import(context.Background(), importTarget{send: f}, importBundle(t)); err != nil {
		t.Fatal(err)
	}
	want := []string{control.AdoptAppAction + " shop/web"}
	if !slices.Equal(f.calls, want) || len(f.checks) != 0 {
		t.Fatalf("calls=%q checks=%v", f.calls, f.checks)
	}
}

// A node in standby leaves its volume for after the switch: nothing is sent
// for it, and any other verdict goes on to the stop question as before.
func TestAStandbyNodesVolumeWaitsForTheSwitch(t *testing.T) {
	f := newFake()
	f.standby = true
	steps, err := exportbundle.Import(context.Background(), importTarget{send: f}, importBundle(t, volumeItem("jay1")))
	if err != nil || len(steps) != 1 || steps[0].Action != "later" || len(f.calls) != 0 || len(f.checks) != 1 {
		t.Fatalf("%v steps=%+v calls=%q checks=%v", err, steps, f.calls, f.checks)
	}
}

func certItem(id, tag string) exportbundle.Item {
	return exportbundle.Item{Kind: "certs", OldID: id, OldRevision: 1, Data: []byte(`{"domain":"example.org"}`), Tag: tag,
		Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box-" + id)}}}
}

// A renewed certificate is a new item under a new fingerprint: the new one is
// adopted and the old record is destroyed, last; a retry does nothing.
func TestARenewedCertificateAdoptsTheNewOneAndDestroysTheOldRecord(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	tag := strings.Repeat("a", exportbundle.TagSize)
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, certItem("old-fp", tag))); err != nil {
		t.Fatal(err)
	}
	if len(f.certPuts) != 1 || len(f.have["certs"]) != 1 {
		t.Fatalf("first import: puts %v have %v", f.certPuts, f.have["certs"])
	}
	steps, err := exportbundle.Import(context.Background(), tgt, importBundle(t, certItem("new-fp", strings.Repeat("b", exportbundle.TagSize))))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.certPuts) != 2 || len(f.certDestroys) != 1 || f.certDestroys[0] != f.have["certs"]["new-fp"].NewID && f.certDestroys[0] == "" {
		t.Fatalf("puts %v destroys %v", f.certPuts, f.certDestroys)
	}
	if _, ok := f.have["certs"]["old-fp"]; ok || len(f.have["certs"]) != 1 {
		t.Fatalf("old record still there: %v", f.have["certs"])
	}
	if steps[len(steps)-1].Action != "remove" {
		t.Fatalf("the removal is not last: %+v", steps)
	}
	// The same second bundle again: nothing left to do.
	before := len(f.certDestroys) + len(f.certPuts)
	if _, err = exportbundle.Import(context.Background(), tgt, importBundle(t, certItem("new-fp", strings.Repeat("b", exportbundle.TagSize)))); err != nil || len(f.certDestroys)+len(f.certPuts) != before {
		t.Fatalf("a retry wrote: %v %v", err, f.certDestroys)
	}
}

// A certificate that changed under the same fingerprint stops the plan by name
// and sends nothing: only a removal and a new item are possible.
func TestAChangedCertificateUnderTheSameFingerprintStopsByName(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	if _, err := exportbundle.Import(context.Background(), tgt, importBundle(t, certItem("fp", strings.Repeat("a", exportbundle.TagSize)))); err != nil {
		t.Fatal(err)
	}
	puts := len(f.certPuts)
	_, err := exportbundle.Import(context.Background(), tgt, importBundle(t, certItem("fp", strings.Repeat("b", exportbundle.TagSize))))
	if err == nil || !strings.Contains(err.Error(), "certs/fp") || len(f.certPuts) != puts || len(f.certDestroys) != 0 {
		t.Fatalf("err = %v puts %v destroys %v", err, f.certPuts, f.certDestroys)
	}
}

func userItem(id, data string) exportbundle.Item {
	return exportbundle.Item{Kind: "users", OldID: id, OldRevision: 1, Data: []byte(data)}
}

// A second export where an account changed and another is gone: the changed one
// is replaced under the digest the cluster recorded, the gone one is removed
// last, and the same bundle again sends nothing.
func TestAChangedAccountIsReplacedAndOneThatIsGoneIsRemoved(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	first := importBundle(t, userItem("alice", `{"ID":"alice","Username":"alice","Enabled":true}`), userItem("bob", `{"ID":"bob","Username":"bob","Enabled":true}`))
	if _, err := exportbundle.Import(context.Background(), tgt, first); err != nil {
		t.Fatal(err)
	}
	second := importBundle(t, userItem("alice", `{"ID":"alice","Username":"alice","Enabled":false}`))
	f.calls = nil
	steps, err := exportbundle.Import(context.Background(), tgt, second)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, ",") != "adopt-user alice,adopt-user bob" || steps[0].Action != "replace" || steps[len(steps)-1].Action != "remove" {
		t.Fatalf("calls %v steps %+v", f.calls, steps)
	}
	if _, ok := f.have["users"]["bob"]; ok || len(f.have["users"]) != 1 {
		t.Fatalf("have = %v", f.have["users"])
	}
	f.calls = nil
	if _, err = exportbundle.Import(context.Background(), tgt, second); err != nil || len(f.calls) != 0 {
		t.Fatalf("a second run sent %v (%v)", f.calls, err)
	}
}

// The account that runs the import is replaced after every other adoption, so
// its own session lasts until the rest is done.
func TestTheAccountThatRunsTheImportIsReplacedLast(t *testing.T) {
	f := newFake()
	f.self = "alice"
	tgt := importTarget{send: f}
	first := importBundle(t, userItem("alice", `{"ID":"alice","Username":"alice","Enabled":true}`), userItem("bob", `{"ID":"bob","Username":"bob","Enabled":true}`))
	if _, err := exportbundle.Import(context.Background(), tgt, first); err != nil {
		t.Fatal(err)
	}
	second := importBundle(t, userItem("alice", `{"ID":"alice","Username":"alice","Enabled":true,"SystemAdmin":true}`), userItem("bob", `{"ID":"bob","Username":"bob","Enabled":false}`), item("storage", "n1/data", false), item("node-shell", "policy", false))
	f.calls = nil
	if _, err := exportbundle.Import(context.Background(), tgt, second); err != nil {
		t.Fatal(err)
	}
	// Plain order is storage, alice, bob, node-shell; alice, who runs the import, is last of all.
	want := "adopt-storage n1/data,adopt-user bob,adopt-node-shell policy,adopt-user alice"
	if got := strings.Join(f.calls, ","); got != want {
		t.Fatalf("calls %s, want %s", got, want)
	}
}

// An account that names a verifier the bundle does not carry is refused by
// name, before anything is sent.
func TestAnAccountNamingAMissingVerifierIsRefusedByName(t *testing.T) {
	data := `{"ID":"alice","Username":"alice","Enabled":true,"Credentials":[{"ID":"pw","Method":"password","VerifierRef":"vault/builtin/system/credentials/p@1","Enabled":true}]}`
	b := importBundle(t, userItem("alice", data))
	err := checkItems(b)
	if err == nil || !strings.Contains(err.Error(), "alice") || !strings.Contains(err.Error(), "vault/builtin/system/credentials/p@1") {
		t.Fatalf("err = %v", err)
	}
	with := importBundle(t, userItem("alice", data), item("user-credentials", "vault/builtin/system/credentials/p@1", true))
	if err := checkItems(with); err != nil {
		t.Fatalf("a complete bundle was refused: %v", err)
	}
}

func registryItem(oldID, data string) exportbundle.Item {
	return exportbundle.Item{Kind: "registries", OldID: oldID, OldRevision: 1, Data: []byte(data)}
}

const externalGhcr = `{"Type":"external","Source":{"Tenant":"t","ID":"ghcr","Authority":"ghcr.io","Repository":"team/**","Enabled":%s}}`
const hostedMain = `{"Type":"hosted","Spec":{"Tenant":"t","ID":"main","Enabled":%s}}`

// An external registry source that a later export carries differently is
// replaced in place, and one it no longer carries is removed, last. The same
// bundle again changes nothing.
func TestAnExternalRegistryIsReplacedAndRemovedBySecondExport(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	ctx := context.Background()
	if _, err := exportbundle.Import(ctx, tgt, importBundle(t, registryItem("external/t/ghcr", fmt.Sprintf(externalGhcr, "true")), registryItem("external/t/gone", fmt.Sprintf(externalGhcr, "true")))); err != nil {
		t.Fatal(err)
	}
	second := importBundle(t, registryItem("external/t/ghcr", fmt.Sprintf(externalGhcr, "false")))
	steps, err := exportbundle.Import(ctx, tgt, second)
	if err != nil {
		t.Fatal(err)
	}
	if steps[len(steps)-1].Action != "remove" || steps[len(steps)-1].OldID != "external/t/gone" {
		t.Fatalf("the removal is not last: %+v", steps)
	}
	if _, gone := f.have["registries"]["external/t/gone"]; gone || len(f.have["registries"]) != 1 {
		t.Fatalf("registries after the second import: %v", f.have["registries"])
	}
	calls := len(f.calls)
	if _, err := exportbundle.Import(ctx, tgt, second); err != nil || len(f.calls) != calls {
		t.Fatalf("a retry wrote: %v %q", err, f.calls[calls:])
	}
}

// A hosted registry runs over its adopted volume: a later export that changes
// or drops it stops by name and sends nothing, instead of leaving it silently.
func TestAHostedRegistryThatChangedOrWentStopsByName(t *testing.T) {
	for name, items := range map[string][]exportbundle.Item{
		"changed": {registryItem("hosted/t/main", fmt.Sprintf(hostedMain, "false"))},
		"dropped": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			tgt := importTarget{send: f}
			ctx := context.Background()
			if _, err := exportbundle.Import(ctx, tgt, importBundle(t, registryItem("hosted/t/main", fmt.Sprintf(hostedMain, "true")))); err != nil {
				t.Fatal(err)
			}
			calls := len(f.calls)
			_, err := exportbundle.Import(ctx, tgt, importBundle(t, items...))
			if err == nil || !strings.Contains(err.Error(), "t/main") || !strings.Contains(err.Error(), "hosted registry") || len(f.calls) != calls {
				t.Fatalf("err = %v calls %q", err, f.calls[calls:])
			}
		})
	}
}

// The dry run of a bundle that changes or drops a hosted registry stops by
// name as the import does, before the old cluster is stopped; and an external
// source's first import only adopts (no bind or start), so the entry is as the
// adoption left it when the second export comes.
func TestDryRunStopsOnAHostedRegistryThatChangedAndImportNeverBindsExternal(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	ctx := context.Background()
	first := importBundle(t, registryItem("hosted/t/main", fmt.Sprintf(hostedMain, "true")), registryItem("external/t/ghcr", fmt.Sprintf(externalGhcr, "true")))
	if _, err := exportbundle.Import(ctx, tgt, first); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "bind") {
			t.Fatalf("the import bound a source: %q", f.calls)
		}
	}
	var out bytes.Buffer
	err := dryRunImport(ctx, &out, tgt, importBundle(t, registryItem("hosted/t/main", fmt.Sprintf(hostedMain, "false")), registryItem("external/t/ghcr", fmt.Sprintf(externalGhcr, "true"))))
	if err == nil || !strings.Contains(out.String(), "t/main") {
		t.Fatalf("dry run err = %v\n%s", err, out.String())
	}
}

// A network that changed between the two exports is sent as a replacement; the
// cluster decides whether the change can be made in place and, when it cannot
// (a pool, a member, the gateway mode), refuses by name with the way out. Once
// the standby is emptied the changed export imports as a first import, exactly
// as it would on a standby that never held the first one.
func TestAChangedNetworkIsSentAsAReplacementAndAnEmptiedStandbyTakesTheNewExport(t *testing.T) {
	network := func(members string) exportbundle.Item {
		return exportbundle.Item{Kind: "networks", OldID: "t/net", OldRevision: 1, Data: []byte(`{"Tenant":"t","Name":"net","Members":` + members + `}`)}
	}
	ctx := context.Background()
	f := newFake()
	if _, err := exportbundle.Import(ctx, importTarget{send: f}, importBundle(t, network(`[{"Node":"n1"}]`))); err != nil {
		t.Fatal(err)
	}
	changed := importBundle(t, network(`[{"Node":"n1"},{"Node":"n2"}]`))
	calls := len(f.calls)
	steps, err := exportbundle.Import(ctx, importTarget{send: f}, changed)
	if err != nil || len(steps) != 1 || steps[0].Action != "replace" || len(f.calls) != calls+1 {
		t.Fatalf("err = %v steps %+v calls %q", err, steps, f.calls[calls:])
	}
	emptied, fresh := newFake(), newFake()
	if _, err := exportbundle.Import(ctx, importTarget{send: emptied}, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := exportbundle.Import(ctx, importTarget{send: fresh}, changed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(emptied.calls, fresh.calls) || !maps.EqualFunc(emptied.have["networks"], fresh.have["networks"], func(a, b exportbundle.Adopted) bool { return a == b }) {
		t.Fatalf("emptied %q %v, fresh %q %v", emptied.calls, emptied.have["networks"], fresh.calls, fresh.have["networks"])
	}
}

// A domain that a later export carries differently is replaced and one it no
// longer carries is removed, last; the same bundle again changes nothing.
func TestADomainIsReplacedAndRemovedBySecondExport(t *testing.T) {
	f := newFake()
	tgt := importTarget{send: f}
	ctx := context.Background()
	domain := func(host, owner string) exportbundle.Item {
		return exportbundle.Item{Kind: "domains", OldID: host, OldRevision: 1, Data: []byte(`{"Op":"domain-add","Address":"` + host + `","Value":{"Owner":{"Kind":"` + owner + `"}}}`)}
	}
	if _, err := exportbundle.Import(ctx, tgt, importBundle(t, domain("example.com", "cluster"), domain("gone.org", "cluster"))); err != nil {
		t.Fatal(err)
	}
	// The same owner under a new old revision (the old point's Since moved) is
	// a replacement that only moves the record.
	moved := domain("example.com", "cluster")
	moved.OldRevision = 5
	if steps, err := exportbundle.Import(ctx, tgt, importBundle(t, moved, domain("gone.org", "cluster"))); err != nil || len(steps) == 0 || steps[0].Action != "replace" {
		t.Fatalf("the moved record: %v %+v", err, steps)
	}
	second := importBundle(t, domain("example.com", "tenant"))
	steps, err := exportbundle.Import(ctx, tgt, second)
	if err != nil {
		t.Fatal(err)
	}
	if steps[len(steps)-1].Action != "remove" || steps[len(steps)-1].OldID != "gone.org" {
		t.Fatalf("the removal is not last: %+v", steps)
	}
	if _, gone := f.have["domains"]["gone.org"]; gone || len(f.have["domains"]) != 1 {
		t.Fatalf("domains after the second import: %v", f.have["domains"])
	}
	calls := len(f.calls)
	if _, err := exportbundle.Import(ctx, tgt, second); err != nil || len(f.calls) != calls {
		t.Fatalf("a retry wrote: %v %q", err, f.calls[calls:])
	}
}

// A tenant that a later export carries differently is replaced; one it no
// longer carries stops the import, and its dry run, by name before anything is
// written: an import never removes a tenant.
func TestATenantIsReplacedAndOneThatWentStopsByName(t *testing.T) {
	tenant := func(id, nodes string) exportbundle.Item {
		return exportbundle.Item{Kind: "tenants", OldID: id, OldRevision: 1, Data: []byte(`{"ID":"` + id + `","AllowedNodes":` + nodes + `}`)}
	}
	f := newFake()
	tgt := importTarget{send: f}
	ctx := context.Background()
	if _, err := exportbundle.Import(ctx, tgt, importBundle(t, tenant("shop", `["n1"]`), tenant("old", `[]`))); err != nil {
		t.Fatal(err)
	}
	second := importBundle(t, tenant("shop", `["n1","n2"]`), tenant("old", `[]`))
	steps, err := exportbundle.Import(ctx, tgt, second)
	if err != nil || len(steps) != 2 || steps[0].Action != "skip" || steps[1].Action != "replace" {
		t.Fatalf("the replacement: %v %+v", err, steps)
	}
	calls := len(f.calls)
	if _, err := exportbundle.Import(ctx, tgt, second); err != nil || len(f.calls) != calls {
		t.Fatalf("a retry wrote: %v %q", err, f.calls[calls:])
	}
	gone := importBundle(t, tenant("shop", `["n1","n2"]`))
	var out bytes.Buffer
	if err := dryRunImport(ctx, &out, tgt, gone); err == nil || !strings.Contains(out.String(), "the tenant old is gone") || len(f.calls) != calls {
		t.Fatalf("dry run err = %v calls %q", err, f.calls[calls:])
	}
	if _, err := exportbundle.Import(ctx, tgt, gone); err == nil || !strings.Contains(err.Error(), "does not remove a tenant") || len(f.have["tenants"]) != 2 {
		t.Fatalf("import err = %v have %v", err, f.have["tenants"])
	}
}

// A network that a later export carries differently is sent as a replacement;
// one it no longer carries stops the import, and its dry run, by name before
// anything is written: an import never removes a network.
func TestANetworkIsReplacedAndOneThatWentStopsByName(t *testing.T) {
	network := func(name, toggles string) exportbundle.Item {
		return exportbundle.Item{Kind: "networks", OldID: "t/" + name, OldRevision: 1, Data: []byte(`{"Tenant":"t","Name":"` + name + `","Members":[],"Toggles":` + toggles + `}`)}
	}
	f := newFake()
	tgt := importTarget{send: f}
	ctx := context.Background()
	if _, err := exportbundle.Import(ctx, tgt, importBundle(t, network("lan", `[]`), network("old", `[]`))); err != nil {
		t.Fatal(err)
	}
	second := importBundle(t, network("lan", `["bridge-inbound"]`), network("old", `[]`))
	steps, err := exportbundle.Import(ctx, tgt, second)
	if err != nil || len(steps) != 2 || steps[0].Action != "replace" || steps[1].Action != "skip" {
		t.Fatalf("the replacement: %v %+v", err, steps)
	}
	gone := importBundle(t, network("lan", `["bridge-inbound"]`))
	calls := len(f.calls)
	var out bytes.Buffer
	if err := dryRunImport(ctx, &out, tgt, gone); err == nil || !strings.Contains(out.String(), "the network t/old is gone") || len(f.calls) != calls {
		t.Fatalf("dry run err = %v out %q calls %q", err, out.String(), f.calls[calls:])
	}
	if _, err := exportbundle.Import(ctx, tgt, gone); err == nil || !strings.Contains(err.Error(), "does not remove a network") || len(f.have["networks"]) != 2 {
		t.Fatalf("import err = %v have %v", err, f.have["networks"])
	}
}
