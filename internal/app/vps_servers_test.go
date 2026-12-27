// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/vps"
)

const testVPSWait = 10 * time.Minute

type fakeVPSProvider struct {
	vps.ManagedProvider
	instances []vps.Instance
	listErr   error
	createErr error
	created   []vps.CreateRequest
	deleteErr error
	deleted   []string
	power     []string
	createID  string                  // the ID Create answers
	details   map[string]vps.Instance // Instance(id); the list may leave fields out
	reads     int
}

func (f *fakeVPSProvider) Instance(_ context.Context, id string) (vps.Instance, error) {
	f.reads++
	if in, ok := f.details[id]; ok {
		return in, nil
	}
	for _, in := range f.instances {
		if in.ID == id {
			return in, nil
		}
	}
	return vps.Instance{}, &vps.Error{Kind: vps.KindNotFound}
}

func (f *fakeVPSProvider) Shutdown(_ context.Context, id string) error {
	f.power = append(f.power, "shutdown "+id)
	return nil
}

func (f *fakeVPSProvider) Start(_ context.Context, id string) error {
	f.power = append(f.power, "start "+id)
	return nil
}

func (f *fakeVPSProvider) Delete(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return f.deleteErr
}

func (f *fakeVPSProvider) Instances(context.Context) ([]vps.Instance, error) {
	return f.instances, f.listErr
}

func (f *fakeVPSProvider) Create(_ context.Context, q vps.CreateRequest) (vps.Instance, error) {
	f.created = append(f.created, q)
	if f.createErr != nil {
		return vps.Instance{}, f.createErr
	}
	return vps.Instance{ID: f.createID, Name: q.Name, Zone: q.Zone, Status: vps.StatusPending}, nil
}

func TestVPSPowerReadsBeforeAsking(t *testing.T) {
	ctx := context.Background()
	server := control.VPSServer{Name: "edge-1", Phase: control.VPSStopping, InstanceID: "INSTANCE-1"}
	f := &fakeVPSProvider{instances: []vps.Instance{{ID: "INSTANCE-1", Status: vps.StatusActive}}}
	if o, sent := powerVPS(ctx, f, server, false); o.Action != "" || sent || len(f.power) != 0 {
		t.Fatalf("paced = %+v %v %v", o, sent, f.power)
	}
	if o, sent := powerVPS(ctx, f, server, true); o.Action != "" || !sent || len(f.power) != 1 || f.power[0] != "shutdown INSTANCE-1" {
		t.Fatalf("shutdown = %+v %v %v", o, sent, f.power)
	}
	f.instances[0].Status = vps.StatusWorking
	if o, sent := powerVPS(ctx, f, server, true); o.Action != "" || sent || len(f.power) != 1 {
		t.Fatalf("vendor job running must not ask again = %+v %v", o, f.power)
	}
	f.instances[0].Status = vps.StatusOff
	if o, _ := powerVPS(ctx, f, server, true); o.Action != control.VPSStopped || len(f.power) != 1 {
		t.Fatalf("off = %+v %v", o, f.power)
	}
	server.Phase = control.VPSStarting
	if o, sent := powerVPS(ctx, f, server, true); o.Action != "" || !sent || f.power[1] != "start INSTANCE-1" {
		t.Fatalf("start = %+v %v", o, f.power)
	}
	f.instances[0].Status = vps.StatusActive
	if o, _ := powerVPS(ctx, f, server, true); o.Action != control.VPSStarted {
		t.Fatalf("active = %+v", o)
	}
	f = &fakeVPSProvider{listErr: &vps.Error{Kind: vps.KindTransport}}
	if o, sent := powerVPS(ctx, f, server, true); o.Action != "" || sent || len(f.power) != 0 {
		t.Fatalf("unreadable = %+v", o)
	}
}

type fakeVPSCatalog struct {
	fakeVPSProvider
	imageZone string
	flavorQ   vps.FlavorQuery
}

func (f *fakeVPSCatalog) Zones(context.Context) ([]vps.Zone, error) {
	return []vps.Zone{{ID: "KR1-Z01"}}, nil
}
func (f *fakeVPSCatalog) Images(_ context.Context, zone string) ([]vps.Image, error) {
	f.imageZone = zone
	return nil, nil
}
func (f *fakeVPSCatalog) Flavors(_ context.Context, q vps.FlavorQuery) ([]vps.Flavor, error) {
	f.flavorQ = q
	return []vps.Flavor{{ID: "F1"}}, nil
}
func (f *fakeVPSCatalog) SSHKeys(context.Context) ([]vps.SSHKey, error) { return nil, nil }
func (f *fakeVPSCatalog) Scripts(context.Context) ([]vps.Script, error) { return nil, nil }

func TestReadVPSOfferNarrowsByZone(t *testing.T) {
	f := &fakeVPSCatalog{}
	o, err := readVPSOffer(context.Background(), f, control.VPSOfferQuery{Account: "main", Zone: "KR1-Z01", Flavors: vps.FlavorQuery{MinVCPU: 2}}, time.Unix(5, 0))
	if err != nil || o.Account != "main" || o.At != 5 || len(o.Flavors) != 1 || f.imageZone != "KR1-Z01" || len(f.flavorQ.Zones) != 1 || f.flavorQ.MinVCPU != 2 {
		t.Fatalf("offer = %+v %+v, %v", o, f.flavorQ, err)
	}
}

func TestVPSEnrollStepFirstKeyWins(t *testing.T) {
	server := managedTarget([32]byte{}, control.VPSServer{Name: "edge-1"})
	var d membership.Directory
	if got := vpsEnrollStep(server, d, "aa"); got != vpsEnrollReport {
		t.Fatal("new", got)
	}
	d.Entries = []membership.Entry{{Peer: config.Peer{ID: server.Node, Name: "edge-1", Key: "aa"}, Phase: membership.Invited}}
	if got := vpsEnrollStep(server, d, "aa"); got != vpsEnrollWait {
		t.Fatal("invited", got)
	}
	if got := vpsEnrollStep(server, d, "bb"); got != vpsEnrollConflict {
		t.Fatal("other key while invited", got)
	}
	server.Invitation = &membership.Invitation{Target: config.Peer{ID: "edge-1", Key: "aa"}}
	if got := vpsEnrollStep(server, d, "aa"); got != vpsEnrollDone {
		t.Fatal("signed", got)
	}
	if got := vpsEnrollStep(server, d, "bb"); got != vpsEnrollConflict {
		t.Fatal("other key after signing", got)
	}
}

// The instance is known by the ID the Create answered: create-sent is
// committed first, the Create sent once, its ID recorded (instance-created)
// and then read by that ID only (iwinv returns no description through its
// API, so nothing else links it).
func TestVPSCreateTracksTheAnsweredInstanceID(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	server := control.VPSServer{Name: "edge-1", Zone: "KR1-Z01", Image: "PIMAGE-u", Flavor: "F1", SSHKeys: []string{"K1"}, Script: "S1", CreatedAt: now.Add(-time.Minute).Unix()}
	ctx := context.Background()
	f := &fakeVPSProvider{createID: "INSTANCE-1"}
	if o := lookupVPSCreate(ctx, f, server, now, "", nil, testVPSWait); o.Action != control.VPSCreateSent || len(f.created) != 0 {
		t.Fatalf("first tick = %+v, created %+v", o, f.created)
	}
	id, o := sendVPSCreate(ctx, f, server, "sfc:01000000:op-1")
	if id != "INSTANCE-1" || o.Action != "" || len(f.created) != 1 || f.created[0].Description != "sfc:01000000:op-1" || f.created[0].Script != "S1" {
		t.Fatalf("send = %q %+v, created %+v", id, o, f.created)
	}
	server.CreateSentAt = now.Unix()
	// the answered ID goes on the record first
	if o := lookupVPSCreate(ctx, f, server, now.Add(time.Minute), id, nil, testVPSWait); o != (vpsOutcome{Action: control.VPSInstanceCreated, InstanceID: "INSTANCE-1"}) {
		t.Fatalf("record id = %+v", o)
	}
	server.InstanceID = id
	// not readable by ID yet, then pending, then active with an address
	if o := lookupVPSCreate(ctx, f, server, now.Add(time.Minute), "", nil, testVPSWait); o.Action != "" {
		t.Fatalf("not yet = %+v", o)
	}
	f.details = map[string]vps.Instance{id: {ID: id, Status: vps.StatusPending}}
	if o := lookupVPSCreate(ctx, f, server, now.Add(2*time.Minute), "", nil, testVPSWait); o.Action != "" {
		t.Fatalf("pending = %+v", o)
	}
	f.details[id] = vps.Instance{ID: id, Status: vps.StatusActive, PublicIPv4: "203.0.113.9"}
	if o := lookupVPSCreate(ctx, f, server, now.Add(3*time.Minute), "", nil, testVPSWait); o != (vpsOutcome{Action: control.VPSInstalling, InstanceID: id, PublicIP: "203.0.113.9"}) {
		t.Fatalf("active = %+v", o)
	}
	f.details[id] = vps.Instance{ID: id, Status: vps.StatusError}
	if o := lookupVPSCreate(ctx, f, server, now.Add(3*time.Minute), "", nil, testVPSWait); o.Action != control.VPSFailed || o.InstanceID != id {
		t.Fatalf("error = %+v", o)
	}
	// past the deadline the failure keeps the ID, so 'sfcli vps delete' can remove it
	f.details[id] = vps.Instance{ID: id, Status: vps.StatusPending}
	if o := lookupVPSCreate(ctx, f, server, now.Add(testVPSWait+time.Minute), "", nil, testVPSWait); o.Action != control.VPSFailed || o.InstanceID != id || o.Failure != "TIMEOUT" {
		t.Fatalf("late = %+v", o)
	}
	if len(f.created) != 1 {
		t.Fatalf("creates %d", len(f.created))
	}
}

// A Create whose answer was lost (or a new leader without it) never
// creates again and never looks for the instance by name: the record fails
// at the deadline.
func TestVPSLostCreateReply(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	server := control.VPSServer{Name: "iwtest1", Zone: "kr1_z09", CreatedAt: now.Add(-3 * time.Minute).Unix(), CreateSentAt: now.Add(-2 * time.Minute).Unix()}
	ctx := context.Background()
	f := &fakeVPSProvider{instances: []vps.Instance{{ID: "INSTANCE-same-name", Name: "iwtest1", Zone: "kr1_z09", Status: vps.StatusActive, Started: now}}}
	if o := lookupVPSCreate(ctx, f, server, now, "", nil, testVPSWait); o.Action != "" || o.InstanceID != "" {
		t.Fatalf("lost reply = %+v", o)
	}
	if o := lookupVPSCreate(ctx, f, server, now.Add(testVPSWait), "", nil, testVPSWait); o.Action != control.VPSFailed || o.InstanceID != "" || len(f.created) != 0 || f.reads != 0 {
		t.Fatalf("deadline = %+v, reads %d", o, f.reads)
	}
	// an answered ID another record already holds is not reported again
	if o := lookupVPSCreate(ctx, f, server, now, "INSTANCE-held", []string{"INSTANCE-held"}, testVPSWait); o.Action == control.VPSInstanceCreated {
		t.Fatalf("held id = %+v", o)
	}
	// a vendor refusal on the ID read is a failure with the ID
	server.InstanceID = "INSTANCE-1"
	f = &fakeVPSProvider{}
	f.details = nil
	if o := lookupVPSCreate(ctx, &authFail{f}, server, now, "", nil, testVPSWait); o.Failure != "AUTH" || o.InstanceID != "INSTANCE-1" {
		t.Fatalf("auth = %+v", o)
	}
}

type authFail struct{ *fakeVPSProvider }

func (authFail) Instance(context.Context, string) (vps.Instance, error) {
	return vps.Instance{}, &vps.Error{Kind: vps.KindAuth}
}

func TestVPSCreateErrors(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	server := control.VPSServer{Name: "edge-1", CreatedAt: now.Add(-time.Minute).Unix()}
	ctx := context.Background()
	for _, kind := range []vps.Kind{vps.KindTransport, vps.KindBusy, vps.KindProtocol} {
		f := &fakeVPSProvider{createErr: &vps.Error{Kind: kind}}
		if id, o := sendVPSCreate(ctx, f, server, "t"); o.Action != "" || id != "" {
			t.Fatalf("%s = %+v", kind, o)
		}
	}
	f := &fakeVPSProvider{createErr: &vps.Error{Kind: vps.KindUnavailable}}
	if _, o := sendVPSCreate(ctx, f, server, "t"); o.Action != control.VPSFailed || o.Failure != "UNAVAILABLE" {
		t.Fatalf("unavailable = %+v", o)
	}
	old := server
	old.CreatedAt = now.Add(-testVPSWait - time.Minute).Unix()
	if o := lookupVPSCreate(ctx, &fakeVPSProvider{}, old, now, "", nil, testVPSWait); o.Failure != "TIMEOUT" {
		t.Fatalf("timeout before sending = %+v", o)
	}
}

func TestVPSDeleteInstance(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	known := control.VPSServer{Name: "edge-1", Zone: "kr1_z09", Phase: control.VPSDeleting, InstanceID: "INSTANCE-1", CreateSentAt: now.Unix()}
	f := &fakeVPSProvider{}
	if o := deleteVPSInstance(ctx, f, known, now, "", nil, testVPSWait); o.Action != control.VPSDeleted || len(f.deleted) != 1 || f.deleted[0] != "INSTANCE-1" {
		t.Fatalf("known = %+v, deleted %v", o, f.deleted)
	}
	f = &fakeVPSProvider{deleteErr: &vps.Error{Kind: vps.KindNotFound}}
	if o := deleteVPSInstance(ctx, f, known, now, "", nil, testVPSWait); o.Action != control.VPSDeleted {
		t.Fatalf("not found = %+v", o)
	}
	f = &fakeVPSProvider{deleteErr: &vps.Error{Kind: vps.KindTransport}, instances: []vps.Instance{{ID: "INSTANCE-1"}}}
	if o := deleteVPSInstance(ctx, f, known, now, "", nil, testVPSWait); o.Action != "" {
		t.Fatalf("unknown delete result must keep the record = %+v", o)
	}
	// Already destroyed in the console: iwinv answers BUSY to the delete
	// and an empty detail read; the record goes.
	f = &fakeVPSProvider{deleteErr: &vps.Error{Kind: vps.KindBusy, Code: "DELETED_OR_WORKING_INSTANCE"}}
	if o := deleteVPSInstance(ctx, f, known, now, "", nil, testVPSWait); o.Action != control.VPSDeleted {
		t.Fatalf("gone at the vendor = %+v", o)
	}
	f = &fakeVPSProvider{deleteErr: &vps.Error{Kind: vps.KindBusy, Code: "DELETED_OR_WORKING_INSTANCE"}, instances: []vps.Instance{{ID: "INSTANCE-1", Status: vps.StatusWorking}}}
	if o := deleteVPSInstance(ctx, f, known, now, "", nil, testVPSWait); o.Action != "" || !strings.Contains(o.Note, "BUSY") || !strings.Contains(o.Note, "status") {
		t.Fatalf("still at work keeps the record and says why = %+v", o)
	}
	f = &fakeVPSProvider{}
	if o := deleteVPSInstance(ctx, f, control.VPSServer{Name: "edge-1"}, now, "", nil, testVPSWait); o.Action != control.VPSDeleted || len(f.deleted) != 0 {
		t.Fatalf("never sent = %+v", o)
	}
	// Sent, no ID: nothing is deleted by name (a person's same-named
	// instance stays); the record waits for the creating lookup, then goes.
	sent := control.VPSServer{Name: "edge-1", Zone: "kr1_z09", CreateSentAt: now.Unix()}
	f.instances = []vps.Instance{{ID: "INSTANCE-hand", Name: "edge-1", Zone: "kr1_z09", Status: vps.StatusActive, Started: now}}
	if o := deleteVPSInstance(ctx, f, sent, now.Add(time.Minute), "", nil, testVPSWait); o.Action != "" || len(f.deleted) != 0 {
		t.Fatalf("waits = %+v", o)
	}
	if o := deleteVPSInstance(ctx, f, sent, now.Add(testVPSWait+time.Minute), "", nil, testVPSWait); o.Action != control.VPSDeleted || len(f.deleted) != 0 {
		t.Fatalf("after timeout = %+v, deleted %v", o, f.deleted)
	}
	// The vendor refused the Create itself: no instance can turn up late,
	// so the record goes at once; an unknown outcome (TIMEOUT) still waits.
	refused := sent
	refused.Failure = "UNAVAILABLE"
	if o := deleteVPSInstance(ctx, f, refused, now.Add(time.Minute), "", nil, testVPSWait); o.Action != control.VPSDeleted || len(f.deleted) != 0 {
		t.Fatalf("refused create = %+v, deleted %v", o, f.deleted)
	}
	refused.Failure = "TIMEOUT"
	if o := deleteVPSInstance(ctx, f, refused, now.Add(time.Minute), "", nil, testVPSWait); o.Action != "" {
		t.Fatalf("unknown outcome waits = %+v", o)
	}
	// Create answered an ID the leader holds in memory, but the user deleted
	// before instance-created was recorded: that ID is deleted, not left billing.
	f = &fakeVPSProvider{}
	if o := deleteVPSInstance(ctx, f, sent, now.Add(time.Minute), "INSTANCE-7", nil, testVPSWait); o.Action != control.VPSDeleted || len(f.deleted) != 1 || f.deleted[0] != "INSTANCE-7" {
		t.Fatalf("known in memory = %+v, deleted %v", o, f.deleted)
	}
	f = &fakeVPSProvider{}
	if o := deleteVPSInstance(ctx, f, sent, now.Add(time.Minute), "INSTANCE-7", []string{"INSTANCE-7"}, testVPSWait); o.Action != "" || len(f.deleted) != 0 {
		t.Fatalf("an ID another record holds is never deleted = %+v, deleted %v", o, f.deleted)
	}
}

func TestVPSLoginFromInstance(t *testing.T) {
	login, err := vpsLoginFromInstance(vps.Instance{ID: "INSTANCE-1", DefaultUser: "root", DefaultPassword: "pw"})
	if err != nil || login.User != "root" || login.Password != "pw" || login.Key != nil {
		t.Fatalf("login = %+v, %v", login, err)
	}
	_, err = vpsLoginFromInstance(vps.Instance{ID: "INSTANCE-1"})
	if err == nil || strings.Contains(err.Error(), "pw") {
		t.Fatalf("no password = %v", err)
	}
}

// A value made smaller applies to a create already running: it fails at the
// next look (it is not deleted here), and a delete without an ID waits for
// the same value.
func TestVPSCreateTimeoutShrinks(t *testing.T) {
	ctx, now := context.Background(), time.Unix(1_800_000_000, 0)
	sent := control.VPSServer{Name: "edge-1", CreatedAt: now.Unix(), CreateSentAt: now.Unix()}
	later := now.Add(3 * time.Minute)
	if o := lookupVPSCreate(ctx, &fakeVPSProvider{}, sent, later, "", nil, 10*time.Minute); o.Action != "" {
		t.Fatalf("inside the wait: %+v", o)
	}
	if o := lookupVPSCreate(ctx, &fakeVPSProvider{}, sent, later, "", nil, time.Minute); o.Action != control.VPSFailed || o.Failure != "TIMEOUT" {
		t.Fatalf("after the value shrank: %+v", o)
	}
	f := &fakeVPSProvider{}
	if o := deleteVPSInstance(ctx, f, sent, later, "", nil, 10*time.Minute); o.Action != "" {
		t.Fatalf("delete without an id inside the wait: %+v", o)
	}
	if o := deleteVPSInstance(ctx, f, sent, later, "", nil, time.Minute); o.Action != control.VPSDeleted || len(f.deleted) != 0 {
		t.Fatalf("delete without an id after the wait: %+v", o)
	}
}
