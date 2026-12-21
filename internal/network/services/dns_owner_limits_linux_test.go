// SPDX-License-Identifier: Apache-2.0

package services

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/workload"
)

func journalValue(t *testing.T, path string) []byte {
	t.Helper()
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := db.Get("dns-owner")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func options0Roots(f settingsFixture) []string { return f.d.m.protected }

func journalLimits(t *testing.T, path string) (dnsOwnerDisk, Settings, DNSManager) {
	t.Helper()
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Get("dns-owner")
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	var disk dnsOwnerDisk
	if err = json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	s, err := DecodeSettings(disk.Settings)
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDNSManager(disk.DNS)
	if err != nil {
		t.Fatal(err)
	}
	return disk, s, d
}

func rewriteJournal(t *testing.T, path string, edit func(*dnsOwnerDisk)) {
	t.Helper()
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := db.Get("dns-owner")
	if err != nil {
		t.Fatal(err)
	}
	var disk dnsOwnerDisk
	if err = json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	edit(&disk)
	raw, err = json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Write(map[string][]byte{"dns-owner": raw}); err != nil {
		t.Fatal(err)
	}
}

// The journal records the limits, but they are tunables: reopening with other
// values resizes in the same open (0.1.2.5 refused to start when MaxQueries
// was lowered), while identity differences and unknown versions still refuse
// and leave the journal as it was.
func TestDNSOwnerJournalLimitsResizeAndIdentity(t *testing.T) {
	root := t.TempDir()
	n, err := network.OpenManager(filepath.Join(root, "network"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	w, err := workload.OpenManager(filepath.Join(root, "workload"), nil, n)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	f := settingsServing(t)
	path := filepath.Join(root, "dns")
	open := func(views, queries int, edit func(*DNSOwnerOptions)) (*DNSOwner, error) {
		options := dnsCrashDBOptions(f, n, w)
		options.MaxViews, options.MaxQueries = views, queries
		if edit != nil {
			edit(&options)
		}
		return OpenDNSOwner(path, options)
	}
	expect := func(step string, views, queries int) {
		t.Helper()
		disk, s, d := journalLimits(t, path)
		if disk.Limits == nil || disk.Limits.Version != dnsLimitsVersion || disk.Limits.MaxViews != views || disk.Limits.MaxQueries != queries || d.maxViews != views || d.maxQueries != queries || s.maxSlots != views || s.maxUsers != queries {
			t.Fatalf("%s: journal limits block %+v, manager %d/%d, settings %d/%d, want %d/%d", step, disk.Limits, d.maxViews, d.maxQueries, s.maxSlots, s.maxUsers, views, queries)
		}
	}
	cycle := func(step string, views, queries, wantViews, wantQueries int) {
		t.Helper()
		o, err := open(views, queries, nil)
		if err != nil {
			t.Fatalf("%s: open: %v", step, err)
		}
		if o.options.MaxViews != wantViews || o.options.MaxQueries != wantQueries || cap(o.requests) != wantQueries {
			t.Fatalf("%s: running limits %d/%d request slots %d, want %d/%d", step, o.options.MaxViews, o.options.MaxQueries, cap(o.requests), wantViews, wantQueries)
		}
		if err = o.Close(); err != nil {
			t.Fatal(step, err)
		}
		expect(step, wantViews, wantQueries)
	}
	cycle("fresh", 16, 8, 16, 8)
	cycle("same", 16, 8, 16, 8)
	cycle("raise", 32, 64, 32, 64)
	cycle("lower", 4, 2, 4, 2)
	cycle("lower again to the original", 16, 8, 16, 8)

	// A journal written before the limits block existed opens and gains it.
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Limits = nil })
	cycle("before the limits block", 16, 8, 16, 8)

	// An unknown limits version is not guessed at.
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Limits.Version = dnsLimitsVersion + 1 })
	if o, err := open(16, 8, nil); err == nil || !errors.Is(err, ErrLease) {
		if o != nil {
			_ = o.Close()
		}
		t.Fatal("unknown limits version opened", err)
	}
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Limits.Version = dnsLimitsVersion })

	// The three records of the limits must agree with each other.
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Limits.MaxQueries++ })
	if o, err := open(16, 8, nil); err == nil || !errors.Is(err, ErrLease) {
		if o != nil {
			_ = o.Close()
		}
		t.Fatal("disagreeing limits records opened", err)
	}
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Limits.MaxQueries-- })

	// Other roots with the same cluster and owner are not a foreign journal:
	// they are applied in place (the recorded zones stay, the new one is added),
	// whatever the journal state, and nothing is set aside.
	otherRoots := func(o *DNSOwnerOptions) { o.Roots = append(append([]string{}, o.Roots...), "other.test.") }
	for _, stopped := range []bool{true, false} {
		rewriteJournal(t, path, func(d *dnsOwnerDisk) {
			d.Stopped = stopped
			if !stopped {
				gone, _ := currentDNSProcess()
				gone.StartTicks++
				d.Process = &gone
			}
		})
		o, err := open(16, 8, otherRoots)
		if err != nil {
			t.Fatal("other roots blocked the owner", stopped, err)
		}
		if !slices.Contains(o.dns.protected, "other.test.") || len(o.dns.protected) < len(options0Roots(f)) {
			_ = o.Close()
			t.Fatal("the new root was not added, or a recorded one was dropped", o.dns.protected)
		}
		if err = o.Close(); err != nil {
			t.Fatal(err)
		}
		if disk, _, d := journalLimits(t, path); !slices.Contains(disk.Roots, "other.test.") || !slices.Contains(d.protected, "other.test.") {
			t.Fatal("the journal does not record the new roots")
		}
		// Back to the original roots: the added zone stays protected.
		o, err = open(16, 8, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(o.dns.protected, "other.test.") {
			_ = o.Close()
			t.Fatal("a protected zone was dropped when the roots shrank")
		}
		_ = o.Close()
	}
	if m, _ := filepath.Glob(path + ".aside-*"); len(m) != 0 {
		t.Fatal("a roots change set the journal aside", m)
	}

	// Another cluster: the files are not trusted but not needed. A live writer
	// keeps them (named in the error); a dead one, or a clean stop, sets journal
	// and marker aside and the owner starts fresh.
	otherCluster := func(o *DNSOwnerOptions) { o.Cluster[0]++ }
	current, err := currentDNSProcess()
	if err != nil {
		t.Fatal(err)
	}
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Stopped = false; d.Process = &current })
	before, _, _ := journalLimits(t, path)
	if o, err := open(16, 8, otherCluster); err == nil || !strings.Contains(err.Error(), "has not exited") {
		if o != nil {
			_ = o.Close()
		}
		t.Fatal("a live writer was not named as the reason", err)
	}
	if after, _, _ := journalLimits(t, path); !reflect.DeepEqual(before, after) {
		t.Fatal("a refused open rewrote the journal")
	}
	for _, dead := range []string{"stopped", "pid reused", "no identity"} {
		rewriteJournal(t, path, func(d *dnsOwnerDisk) {
			d.Stopped = dead == "stopped"
			gone := current
			gone.StartTicks++
			d.Process = &gone
			if dead == "no identity" {
				d.Process = nil
			}
		})
		raw := journalValue(t, path)
		asidesBefore, _ := filepath.Glob(path + ".aside-owner-*")
		o, err := open(16, 8, otherCluster)
		if err != nil {
			t.Fatal(dead, "a journal of another cluster blocked the owner", err)
		}
		if len(o.dns.views) != 0 {
			_ = o.Close()
			t.Fatal(dead, "the owner did not start fresh")
		}
		if err = o.Close(); err != nil {
			t.Fatal(err)
		}
		asides, _ := filepath.Glob(path + ".aside-owner-*")
		kept := false
		for _, a := range asides {
			if strings.HasSuffix(a, ".owner") {
				continue
			}
			if !slices.Contains(asidesBefore, a) && string(journalValue(t, a)) == string(raw) {
				if _, err := os.Lstat(a + ".owner"); err != nil {
					t.Fatal(dead, "the marker was not moved with the journal", err)
				}
				kept = true
			}
		}
		if !kept {
			t.Fatalf("%s: old journal not kept aside intact: %v", dead, asides)
		}
		// The original cluster again: the fresh files of the other cluster are in turn kept aside.
		if o, err = open(16, 8, nil); err != nil {
			t.Fatal(dead, "back to the original cluster", err)
		}
		_ = o.Close()
	}

	// A journal whose own record names another cluster although its marker
	// matches (damaged or tampered) is set aside the same way; the marker stays.
	rewriteJournal(t, path, func(d *dnsOwnerDisk) { d.Stopped = true; d.Cluster[0]++ })
	raw := journalValue(t, path)
	o, err := open(16, 8, nil)
	if err != nil {
		t.Fatal("a journal naming another cluster blocked the owner", err)
	}
	_ = o.Close()
	m, _ := filepath.Glob(path + ".aside-cluster-owner-*")
	if len(m) != 1 || string(journalValue(t, m[0])) != string(raw) {
		t.Fatal("the journal naming another cluster was not kept aside intact", m)
	}
}

// Setting a foreign journal aside returns the bridge leases its receipts hold,
// forgetting each receipt in the journal as it is done; a failure leaves the
// rest, a retry handles only what is left, and files are set aside only at the
// end.
func TestDNSOwnerForeignJournalReturnsItsBridgesFirst(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "dns")
	current, err := currentDNSProcess()
	if err != nil {
		t.Fatal(err)
	}
	receipts := []dnsBridgeReceipt{
		{Group: 1, Lease: network.BridgeLease{Key: "net/a", Consumer: "dns/1", Pin: reconcile.Lease{Generation: 3, Token: 1}}, Interface: "sfc-a"},
		{Group: 2, Lease: network.BridgeLease{Key: "net/b", Consumer: "dns/2", Pin: reconcile.Lease{Generation: 4, Token: 1}}, Interface: "sfc-b"},
	}
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(dnsOwnerDisk{Schema: 1, Boot: [32]byte{1}, Stopped: true, Bridges: receipts})
	if err = db.Write(map[string][]byte{"dns-owner": raw}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err = os.WriteFile(path+".owner", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	type call struct {
		key, consumer string
		gen           uint64
	}
	var calls []call
	missing := map[string]bool{}
	fail := map[string]error{}
	consumers := map[string]int{}
	present := false
	var presentErr error
	td := dnsBridgeTeardown{
		Return: func(key, consumer string, gen uint64) error {
			calls = append(calls, call{key, consumer, gen})
			if fail[key] != nil {
				return fail[key]
			}
			if missing[key] {
				return storage.ErrMissing
			}
			return nil
		},
		Consumers: func(key string) (int, error) { return consumers[key], nil },
		Present:   func(dnsBridgeReceipt) (bool, error) { return present, presentErr },
	}
	left := func() []uint64 {
		var disk dnsOwnerDisk
		if err := json.Unmarshal(journalValue(t, path), &disk); err != nil {
			t.Fatal(err)
		}
		var groups []uint64
		for _, b := range disk.Bridges {
			groups = append(groups, b.Group)
		}
		return groups
	}
	untouched := func(step string) {
		t.Helper()
		if m, _ := filepath.Glob(path + ".aside-*"); len(m) != 0 {
			t.Fatal(step, "set files aside", m)
		}
		if raw, e := os.ReadFile(path + ".owner"); e != nil || string(raw) != "old" {
			t.Fatal(step, "changed the marker")
		}
	}

	// The second return fails: the first is done and forgotten, the second stays.
	fail["net/b"] = errors.New("interface busy")
	err = setAsideForeignFiles(path, current, [32]byte{1}, td)
	if err == nil || !errors.Is(err, ErrLease) || !strings.Contains(err.Error(), "interface busy") {
		t.Fatal("a failed teardown did not refuse with its reason", err)
	}
	if g := left(); len(g) != 1 || g[0] != 2 || len(calls) != 2 {
		t.Fatal("the returned receipt was not forgotten alone", g, calls)
	}
	untouched("a failed teardown")

	// Retry: only what is left is handled. The bridge has no lease here but
	// other consumers (it is managed and shared), so the interface still being
	// there does not stop it.
	delete(fail, "net/b")
	missing["net/b"], consumers["net/b"], present = true, 2, true
	calls = nil
	if err = setAsideForeignFiles(path, current, [32]byte{1}, td); err != nil {
		t.Fatal("a shared bridge with other consumers blocked the retry", err)
	}
	if len(calls) != 1 || calls[0] != (call{"net/b", "dns/2", 4}) {
		t.Fatal("the retry did not handle only the receipt that was left", calls)
	}
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("the journal was left in place")
	}
	if _, e := os.Lstat(path + ".owner"); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("the marker was left in place")
	}
	if asides, _ := filepath.Glob(path + ".aside-owner-*"); len(asides) != 2 {
		t.Fatal("journal and marker were not kept aside", asides)
	}
}

// With no lease and no consumer on the bridge, an interface that exists is an
// orphan nobody would remove: refuse with the reason; one that is gone, or
// cannot be checked, is decided accordingly.
func TestDNSBridgeTeardownOrphans(t *testing.T) {
	b := dnsBridgeReceipt{Group: 1, Lease: network.BridgeLease{Key: "net/a", Consumer: "dns/1", Pin: reconcile.Lease{Generation: 1, Token: 1}}, Interface: "sfc-a", Index: 7, Namespace: [32]byte{5}}
	forgot := 0
	td := func(present bool, perr error, consumers int) dnsBridgeTeardown {
		return dnsBridgeTeardown{
			Return:    func(string, string, uint64) error { return storage.ErrMissing },
			Consumers: func(string) (int, error) { return consumers, nil },
			Present:   func(dnsBridgeReceipt) (bool, error) { return present, perr },
			Forget:    func(dnsBridgeReceipt) error { forgot++; return nil },
		}
	}
	err := returnDNSBridges([]dnsBridgeReceipt{b}, td(true, nil, 0))
	if err == nil || !strings.Contains(err.Error(), `interface "sfc-a"`) || !strings.Contains(err.Error(), "still exists, no lease for it") || forgot != 0 {
		t.Fatal("an orphan interface was not refused with its reason", err, forgot)
	}
	if err = returnDNSBridges([]dnsBridgeReceipt{b}, td(false, errors.New("other namespace"), 0)); err == nil || forgot != 0 {
		t.Fatal("an interface that cannot be checked counted as gone", err)
	}
	if err = returnDNSBridges([]dnsBridgeReceipt{b}, td(false, nil, 0)); err != nil || forgot != 1 {
		t.Fatal("an interface that is gone was refused", err, forgot)
	}
	if err = returnDNSBridges([]dnsBridgeReceipt{b}, td(true, nil, 3)); err != nil || forgot != 2 {
		t.Fatal("a bridge other consumers keep was refused", err, forgot)
	}
}

// A receipt of an earlier boot cannot name an interface that still exists, and
// one of another namespace than this process's cannot be checked at all.
func TestDNSInterfaceProbe(t *testing.T) {
	boot, other := [32]byte{1}, [32]byte{2}
	probe := dnsInterfaceProbe(boot, boot)
	if here, err := probe(dnsBridgeReceipt{Boot: other, Interface: "lo", Index: 1}); err != nil || here {
		t.Fatal("a receipt of an earlier boot named a live interface", here, err)
	}
	if _, err := probe(dnsBridgeReceipt{Boot: boot, Interface: "lo", Index: 1, Namespace: [32]byte{9}}); err == nil {
		t.Fatal("a receipt of another namespace was checked as if absent")
	}
	if _, err := probe(dnsBridgeReceipt{Interface: "lo", Index: 1, Namespace: [32]byte{9}}); err == nil {
		t.Fatal("a receipt without a boot takes the journal's boot")
	}
	ns, err := network.CurrentNamespace()
	if err != nil {
		t.Fatal(err)
	}
	if here, err := network.InterfacePresent(ns, "lo", 1); err != nil || !here {
		t.Fatal("the loopback interface was not found", here, err)
	}
	if here, err := network.InterfacePresent(ns, "lo", 99); err != nil || here {
		t.Fatal("another index under the same name counted as present", here, err)
	}
	if here, err := network.InterfacePresent(ns, "sfc-no-such-if", 1); err != nil || here {
		t.Fatal("a missing interface counted as present", here, err)
	}
}
