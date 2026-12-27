// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// DNSOwnerPolicy must come from one committed control snapshot. Current is
// called again for admission; a captured configuration is not lasting authority.
//
// The policy is shared by every query of the same view: the owner and the
// Current callback treat every slice in it as read-only, and a function that
// has to sort or extend one copies it first.
type DNSOwnerPolicy struct {
	Unavailable []DNSAddressReference // current serving filter only; names/allocations remain reserved
	// Upstreams is the per-app upstream list (nil: the view's own list).
	// Like Unavailable it is not part of the hashed projection.
	Upstreams        DNSUpstreamLookup
	Catalog          access.Catalog
	Networks         tenancy.Networks
	Authority        Authority
	Actor            string
	Config           DNSConfig
	Bridge           string
	BridgeGeneration uint64 // native journal/pin generation; independent of Source.NetworkGeneration
	MaxConnections   int
	ProtectedZones   []string
	RequestTimeout   time.Duration
}

type DNSOwnerOptions struct {
	Cluster                              [32]byte
	Key                                  ed25519.PrivateKey
	Network                              *network.Manager
	Workload                             *workload.Manager
	Workloads                            func() []*workload.Manager
	Roots                                []string
	MaxViews, MaxQueries, MaxConnections int
	IdleTimeout                          time.Duration
	Current                              func(context.Context, string, string) (DNSOwnerPolicy, error)
	// Permit checks the installed member/current quorum immediately before a
	// new native effect. It is not inferred from a read-only policy snapshot.
	Permit func(context.Context, DNSOwnerPolicy) error
	// Answered, when set, sees each answer before it is sent to the
	// client at source (an address its origin was proven for) and may
	// lower its TTLs; sfcd's egress domain cache opens the addresses it
	// gives here, so a container never holds an address its egress table
	// does not.
	Answered func(source netip.Addr, response *dns.Msg)
	// ShortNames, when set and true, makes a name outside the zones be looked
	// for in the cluster before it is forwarded (feature dns-short-name). It
	// is read per query and is not part of the stored journal.
	ShortNames func() bool
}

type dnsBridgeReceipt struct {
	Group     uint64
	Lease     network.BridgeLease
	Namespace [32]byte
	Interface string
	Index     int
	Boot      [32]byte     `json:",omitzero"`
	Original  *NativeScope `json:",omitempty"`
}
type dnsOwnerDisk struct {
	Schema               uint8
	Cluster, Owner, Boot [32]byte
	Stopped              bool
	Settings, DNS        json.RawMessage
	Bridges              []dnsBridgeReceipt
	Roots                []string
	Process              *dnsProcessIdentity `json:",omitempty"`
	// Limits records the admission limits under their own version, so a later
	// 0.2.x can change how they are applied. Nil in journals written before it.
	Limits *dnsLimits `json:",omitempty"`
}

// dnsLimits is the recorded admission limits of the owner. The limits are
// tunables: opening with other values resizes (dnsOwnerLimits); only identity
// (cluster, owner, boot, roots) must match.
type dnsLimits struct {
	Version              uint8
	MaxViews, MaxQueries int
}

const dnsLimitsVersion = 1

// DNSOwner owns local socket and query I/O. Settings and DNSManager remain the
// ONLY lifecycle algorithms and are synced together before admission/release.
// Close is a process pause: original logical lifetimes/Bridge pins survive it.
type DNSOwner struct {
	effects        sync.Mutex
	mu             sync.Mutex
	options        DNSOwnerOptions
	db             *storage.DB
	settings       Settings
	dns            DNSManager
	bridges        map[uint64]dnsBridgeReceipt
	sockets        map[uint64]*dnsSocketGroup
	boot           [32]byte
	process        dnsProcessIdentity
	ctx            context.Context
	cancel         context.CancelFunc
	closed, failed bool
	lastErr        error
	queryFailures  uint64
	lastQueryError string
	// held counts the queries waiting for an endpoint to be proven (awaitOrigin).
	held map[string]int
	// viewChanged is when each network\'s applied view was last replaced, and
	// policies the last policy read for it.
	viewChanged map[string]time.Time
	policies    map[string]readPolicy
	// holding counts the queries waiting now, over all endpoints.
	holding     int
	requests    chan struct{}
	connections chan struct{}
}

func dnsNativeBoot() ([32]byte, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(strings.TrimSpace(string(raw))) != 36 {
		return [32]byte{}, errors.Join(err, ErrLease)
	}
	return sha256.Sum256(append([]byte("sfc-linux-boot-1/"), raw...)), nil
}

func NativeBootID() ([32]byte, error) { return dnsNativeBoot() }
func (o *DNSOwner) clock() Clock {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return dnsEventClock(o.boot, time.Now(), ts, false, err == nil)
}

func dnsEventClock(boot [32]byte, wall time.Time, mono unix.Timespec, hold bool, certain bool) Clock {
	w, m := wall.Unix(), mono.Sec
	if hold {
		if wall.Nanosecond() != 0 {
			w++
		}
		if mono.Nsec != 0 {
			m++
		}
	}
	return Clock{Boot: boot, Wall: w, Mono: m, Certain: certain}
}
func (o *DNSOwner) holdClock() Clock {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return dnsEventClock(o.boot, time.Now(), ts, true, err == nil)
}

func OpenDNSOwner(path string, options DNSOwnerOptions) (*DNSOwner, error) {
	if len(options.Key) != ed25519.PrivateKeySize || options.Network == nil || options.Current == nil || options.Permit == nil || options.MaxConnections < 1 || options.MaxConnections > 4096 || options.IdleTimeout < time.Second || options.IdleTimeout > time.Minute {
		return nil, fmt.Errorf("open DNS owner: key length %d, network/current/permit set=%v/%v/%v, max connections %d (1..4096), idle timeout %s (1s..1m): %w", len(options.Key), options.Network != nil, options.Current != nil, options.Permit != nil, options.MaxConnections, options.IdleTimeout, ErrLease)
	}
	boot, err := dnsNativeBoot()
	if err != nil {
		return nil, err
	}
	process, err := currentDNSProcess()
	if err != nil {
		return nil, err
	}
	options.Key = slices.Clone(options.Key)
	options.Roots = slices.Clone(options.Roots)
	owner := [32]byte(options.Key.Public().(ed25519.PublicKey))
	if !slices.Equal(options.Key, ed25519.NewKeyFromSeed(options.Key.Seed())) {
		return nil, ErrLease
	}
	m, err := NewSettings(options.Cluster, owner, boot, options.MaxViews, options.MaxQueries)
	if err != nil {
		return nil, err
	}
	d, err := NewDNSManager(options.Cluster, owner, options.Roots, options.MaxViews, options.MaxQueries)
	if err != nil {
		return nil, err
	}
	options.Roots = slices.Clone(d.protected)
	_, markerErr := os.Lstat(path + ".owner")
	fresh := errors.Is(markerErr, os.ErrNotExist)
	if err = dnsOwnerIdentity(path, options.Cluster, owner); errors.Is(err, errDNSOwnerMarker) {
		// The files belong to another cluster or owner. They are not trusted and
		// not needed, but their bridge leases must be returned first.
		if err = setAsideForeignFiles(path, process, boot, dnsBridgeTeardown{Return: options.Network.ReturnConsumer, Consumers: func(key string) (int, error) {
			r, err := options.Network.View(key)
			return len(r.Consumers), err
		}}); err == nil {
			fresh = true // journal and marker are gone: this is a first start
			err = dnsOwnerIdentity(path, options.Cluster, owner)
		}
	}
	if err != nil {
		return nil, err
	}
	db, err := storage.Open(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	o := &DNSOwner{options: options, db: db, settings: m, dns: d, boot: boot, process: process, ctx: ctx, cancel: cancel, bridges: map[uint64]dnsBridgeReceipt{}, sockets: map[uint64]*dnsSocketGroup{}, requests: make(chan struct{}, options.MaxQueries), connections: make(chan struct{}, options.MaxConnections)}
	raw, err := db.Get("dns-owner")
	if err == nil {
		var disk dnsOwnerDisk
		if json.Unmarshal(raw, &disk) != nil || disk.Schema != 1 || disk.Boot == ([32]byte{}) {
			err = fmt.Errorf("DNS owner journal identity/boot: %w", ErrLease)
		} else if disk.Cluster != options.Cluster || disk.Owner != owner {
			err = foreignDNSJournal(disk, process, "cluster-owner", fmt.Errorf("DNS owner journal belongs to another cluster or owner"))
		} else if o.settings, err = DecodeSettings(disk.Settings); err == nil {
			o.dns, err = DecodeDNSManager(disk.DNS)
			if err == nil {
				err = o.adoptJournalLimits(&disk, owner)
			}
			for _, b := range disk.Bridges {
				if err != nil {
					break
				}
				g, ok := o.settings.groups[b.Group]
				if b.Boot == ([32]byte{}) && b.Original == nil {
					b.Boot = disk.Boot // original schema1 receipt, before rebinding
				}
				if !ok || !validDNSBridgeReceipt(b, g) {
					err = fmt.Errorf("DNS owner journal: bridge receipt for group %v is invalid (group known=%v): %w", b.Group, ok, ErrLease)
					break
				}
				if _, duplicate := o.bridges[b.Group]; duplicate {
					err = fmt.Errorf("DNS owner journal: bridge receipt for group %v is listed twice: %w", b.Group, ErrLease)
					break
				}
				o.bridges[b.Group] = b
			}
			if err == nil {
				err = o.resumeJournal(disk)
			}
		}
	} else if errors.Is(err, storage.ErrMissing) && fresh {
		err = nil
	}
	if foreign := (*dnsForeignJournal)(nil); errors.As(err, &foreign) {
		err = o.setAsideJournal(path, foreign, m, d, dnsBridgeTeardownFor(options.Network, o.boot, foreign.diskBoot, o.db))
	}
	if err == nil {
		err = o.save(o.settings, o.dns, false)
	}
	if err != nil {
		cancel()
		_ = db.Close()
		return nil, err
	}
	return o, nil
}

// dnsForeignJournal is a journal that belongs to another cluster, owner or root
// set. It is not trusted, but it is not needed either: the journal is a cache
// of decided state, so it is set aside and the owner starts fresh and rebuilds
// from current Raft and live reports. A journal is set aside when it was closed
// cleanly or when its writer is gone (a crash or power loss leaves every
// journal unclean); it keeps refusing while the writer process still lives, and
// when it cannot be read or has a higher version.
type dnsForeignJournal struct {
	reason  string
	cause   error
	bridges []dnsBridgeReceipt
	// diskBoot is the boot the journal was written in.
	diskBoot [32]byte
}

func (e *dnsForeignJournal) Error() string { return e.cause.Error() }
func (e *dnsForeignJournal) Unwrap() error { return e.cause }

func foreignDNSJournal(disk dnsOwnerDisk, current dnsProcessIdentity, reason string, cause error) error {
	if !disk.Stopped {
		// The DB lock is held while a writer lives and opening it already got
		// it, so no live writer holds the journal. The recorded process is the
		// second proof: refuse only while that very process (same PID and start
		// time, same namespace) is still alive.
		old := disk.Process
		if old != nil && old.PID > 0 && old.StartTicks != 0 && old.NamespaceInode != 0 && old.NamespaceDevice == current.NamespaceDevice && old.NamespaceInode == current.NamespaceInode {
			if err := dnsOriginalProcessEnded(old, current); err != nil {
				return fmt.Errorf("%w (the journal's writer, process %d started at tick %d, has not exited): %w", cause, old.PID, old.StartTicks, err)
			}
		}
	}
	return &dnsForeignJournal{reason, errors.Join(cause, ErrLease), disk.Bridges, disk.Boot}
}

// dnsBridgeTeardown is what returning a journal's bridge leases needs. Return
// gives one consumer lease back; Consumers counts the consumers the network
// manager tracks on a bridge (0 when it has no record); Present says whether a
// receipt's interface still exists; Forget removes a receipt from the journal.
type dnsBridgeTeardown struct {
	Return    func(key, consumer string, generation uint64) error
	Consumers func(key string) (int, error)
	Present   func(dnsBridgeReceipt) (bool, error)
	Forget    func(dnsBridgeReceipt) error
}

// dnsForgetReceipt removes one bridge receipt from the journal row, in its own
// write, so a retry after a failure only handles what is left.
func dnsForgetReceipt(db *storage.DB, group uint64) error {
	raw, err := db.Get("dns-owner")
	if err != nil {
		return err
	}
	var disk dnsOwnerDisk
	if err = json.Unmarshal(raw, &disk); err != nil {
		return err
	}
	disk.Bridges = slices.DeleteFunc(disk.Bridges, func(b dnsBridgeReceipt) bool { return b.Group == group })
	if raw, err = json.Marshal(disk); err != nil {
		return err
	}
	return db.Write(map[string][]byte{"dns-owner": raw})
}

// returnDNSBridges gives back every bridge consumer lease the journal's
// receipts hold, in order, and forgets each receipt as it is done. The bridge
// interface belongs to the network manager, which removes it once its last
// consumer has returned. A lease the manager does not know (ErrMissing) counts
// as returned when the manager tracks other consumers on that bridge (it is
// managed and shared) or when the receipt's interface is really gone; an
// interface that exists with no consumer at all is an orphan nobody would
// remove, which refuses. The first failure stops the teardown; what was
// forgotten stays forgotten.
func returnDNSBridges(bridges []dnsBridgeReceipt, t dnsBridgeTeardown) error {
	for _, b := range bridges {
		err := t.Return(b.Lease.Key, b.Lease.Consumer, b.Lease.Pin.Generation)
		if errors.Is(err, storage.ErrMissing) {
			others, cerr := t.Consumers(b.Lease.Key)
			if cerr != nil && !errors.Is(cerr, storage.ErrMissing) {
				return fmt.Errorf("bridge %q consumer %q has no lease and the bridge's consumers cannot be read: %w", b.Lease.Key, b.Lease.Consumer, cerr)
			}
			if others == 0 {
				here, perr := t.Present(b)
				if perr != nil {
					return fmt.Errorf("bridge %q consumer %q has no lease, the bridge has no consumers and interface %q (namespace %x, index %d) cannot be checked: %w", b.Lease.Key, b.Lease.Consumer, b.Interface, b.Namespace[:8], b.Index, perr)
				}
				if here {
					return fmt.Errorf("interface %q in namespace %x (index %d) still exists, no lease for it and no consumer on bridge %q", b.Interface, b.Namespace[:8], b.Index, b.Lease.Key)
				}
			}
			err = nil
		}
		if err != nil {
			return fmt.Errorf("return bridge %q consumer %q (group %d, interface %q): %w", b.Lease.Key, b.Lease.Consumer, b.Group, b.Interface, err)
		}
		if err = t.Forget(b); err != nil {
			return fmt.Errorf("record the returned bridge %q consumer %q in the journal: %w", b.Lease.Key, b.Lease.Consumer, err)
		}
		logsub.Warnf(logsub.DNS, "DNS owner journal of another identity: returned bridge %q consumer %q (group %d, interface %q)", b.Lease.Key, b.Lease.Consumer, b.Group, b.Interface)
	}
	return nil
}

// dnsBridgeTeardownFor is the teardown over the real network manager.
func dnsBridgeTeardownFor(n *network.Manager, current, journal [32]byte, db *storage.DB) dnsBridgeTeardown {
	return dnsBridgeTeardown{
		Return: n.ReturnConsumer,
		Consumers: func(key string) (int, error) {
			r, err := n.View(key)
			return len(r.Consumers), err
		},
		Present: dnsInterfaceProbe(current, journal),
		Forget:  func(b dnsBridgeReceipt) error { return dnsForgetReceipt(db, b.Group) },
	}
}

// dnsInterfaceProbe answers whether a receipt's interface still exists. A
// receipt from before this boot cannot have one (interfaces do not survive a
// reboot); otherwise the receipt's namespace must be this process's.
func dnsInterfaceProbe(current, journal [32]byte) func(dnsBridgeReceipt) (bool, error) {
	return func(b dnsBridgeReceipt) (bool, error) {
		boot := b.Boot
		if boot == ([32]byte{}) {
			boot = journal
		}
		if boot != current {
			return false, nil
		}
		return network.InterfacePresent(b.Namespace, b.Interface, b.Index)
	}
}

// setAsideJournal first returns the journal's bridge leases, so no interface
// or lease is orphaned (a failure refuses and leaves the journal as it is),
// then renames the journal (never deletes it) with the reason and the time,
// opens a new one and starts from the fresh state.
func (o *DNSOwner) setAsideJournal(path string, f *dnsForeignJournal, m Settings, d DNSManager, t dnsBridgeTeardown) error {
	if err := returnDNSBridges(f.bridges, t); err != nil {
		return fmt.Errorf("DNS owner journal of another identity is kept, its bridges could not be returned: %w: %w", err, ErrLease)
	}
	if err := o.db.Close(); err != nil {
		return errors.Join(err, f)
	}
	aside, err := moveDNSJournalAside(path, f.reason, false)
	if err != nil {
		return errors.Join(err, f)
	}
	db, err := storage.Open(path)
	if err != nil {
		return errors.Join(err, f)
	}
	o.db, o.settings, o.dns, o.bridges = db, m, d, map[uint64]dnsBridgeReceipt{}
	logsub.Warnf(logsub.DNS, "DNS owner journal does not match this owner (%s: %v); it was moved to %s and the owner starts fresh from Raft and live reports", f.reason, f.cause, aside)
	return nil
}

// moveDNSJournalAside renames the journal (and, when withMarker, its owner
// marker) to `<path>.aside-<reason>-<unix>[-n]`. It never replaces an earlier
// aside copy and never deletes.
func moveDNSJournalAside(path, reason string, withMarker bool) (string, error) {
	aside := fmt.Sprintf("%s.aside-%s-%d", path, reason, time.Now().Unix())
	for i := 2; ; i++ {
		_, e1 := os.Lstat(aside)
		_, e2 := os.Lstat(aside + ".owner")
		if errors.Is(e1, os.ErrNotExist) && errors.Is(e2, os.ErrNotExist) {
			break
		}
		aside = fmt.Sprintf("%s.aside-%s-%d-%d", path, reason, time.Now().Unix(), i)
	}
	if err := os.Rename(path, aside); err != nil {
		return "", err
	}
	if withMarker {
		if err := os.Rename(path+".owner", aside+".owner"); err != nil {
			return "", errors.Join(err, os.Rename(aside, path))
		}
	}
	return aside, nil
}

// setAsideForeignFiles handles files whose owner marker names another cluster
// or owner. Opening the DB proves no live writer holds it; an unclean journal
// is set aside only when its recorded writer is gone. The journal's bridge
// leases are returned first: a failure refuses and leaves every file as it is.
func setAsideForeignFiles(path string, current dnsProcessIdentity, boot [32]byte, t dnsBridgeTeardown) error {
	db, err := storage.Open(path)
	if err != nil {
		return err
	}
	raw, err := db.Get("dns-owner")
	if err != nil {
		_ = db.Close()
		return fmt.Errorf("DNS owner marker names another owner and its journal is unreadable, kept: %w", errors.Join(err, ErrLease))
	}
	var disk dnsOwnerDisk
	if json.Unmarshal(raw, &disk) != nil || disk.Schema != 1 || disk.Boot == ([32]byte{}) {
		_ = db.Close()
		return fmt.Errorf("DNS owner marker names another owner and its journal is unreadable, kept: %w", ErrLease)
	}
	cause := fmt.Errorf("DNS owner marker names another cluster or owner than the running one")
	var f *dnsForeignJournal
	if e := foreignDNSJournal(disk, current, "owner", cause); !errors.As(e, &f) {
		_ = db.Close()
		return e
	}
	if t.Present == nil {
		t.Present = dnsInterfaceProbe(boot, f.diskBoot)
	}
	if t.Forget == nil {
		t.Forget = func(b dnsBridgeReceipt) error { return dnsForgetReceipt(db, b.Group) }
	}
	if err = returnDNSBridges(f.bridges, t); err != nil {
		_ = db.Close()
		return fmt.Errorf("DNS owner journal of another identity is kept, its bridges could not be returned: %w: %w", err, ErrLease)
	}
	if err = db.Close(); err != nil {
		return err
	}
	aside, err := moveDNSJournalAside(path, f.reason, true)
	if err != nil {
		return err
	}
	logsub.Warnf(logsub.DNS, "DNS owner journal belongs to another cluster or owner; it and its marker were moved to %s and the owner starts fresh from Raft and live reports", aside)
	return nil
}

// adoptJournalLimits checks the journal's identity and makes the owner's
// limits agree with the running options. Identity (cluster, owner, boot,
// roots) differing is a refusal. Limits differing is not: the decoded state is
// resized to the running limits and written with the next save. A limit the
// live state does not fit keeps the recorded value, logged once; the owner
// then runs with the recorded limits and retries at the next open.
func (o *DNSOwner) adoptJournalLimits(disk *dnsOwnerDisk, owner [32]byte) error {
	options := o.options
	if o.settings.cluster != options.Cluster || o.settings.owner != owner || o.dns.cluster != options.Cluster || o.dns.owner != owner {
		return foreignDNSJournal(*disk, o.process, "identity", fmt.Errorf("DNS owner journal records another cluster or owner than the running one (cluster match %v, owner match %v)", o.dns.cluster == options.Cluster, o.dns.owner == owner))
	}
	if o.settings.boot != disk.Boot {
		return fmt.Errorf("DNS owner journal settings and journal disagree on the boot: %w", ErrLease)
	}
	if disk.Limits != nil && disk.Limits.Version != dnsLimitsVersion {
		return fmt.Errorf("DNS owner journal limits version %d is not supported (%d): %w", disk.Limits.Version, dnsLimitsVersion, ErrLease)
	}
	if o.dns.maxViews != o.settings.maxSlots || o.dns.maxQueries != o.settings.maxUsers || disk.Limits != nil && (disk.Limits.MaxViews != o.dns.maxViews || disk.Limits.MaxQueries != o.dns.maxQueries) {
		return fmt.Errorf("DNS owner journal records different limits in its settings (slots %d users %d), views (%d/%d) and limits block: %w", o.settings.maxSlots, o.settings.maxUsers, o.dns.maxViews, o.dns.maxQueries, ErrLease)
	}
	if o.dns.maxViews != options.MaxViews || o.dns.maxQueries != options.MaxQueries {
		s, d, err := resizeDNSLimits(o.settings, o.dns, options.MaxViews, options.MaxQueries)
		if err != nil {
			logsub.Changed(logsub.DNS, "owner-limits", "DNS owner limits stay at the recorded views %d / queries %d, running options ask views %d / queries %d: %v", o.dns.maxViews, o.dns.maxQueries, options.MaxViews, options.MaxQueries, err)
			o.options.MaxViews, o.options.MaxQueries = o.dns.maxViews, o.dns.maxQueries
			o.requests = make(chan struct{}, o.options.MaxQueries)
			return nil
		}
		logsub.ClearChanged(logsub.DNS, "owner-limits")
		logsub.Infof(logsub.DNS, "DNS owner limits resized from views %d / queries %d to views %d / queries %d", o.dns.maxViews, o.dns.maxQueries, options.MaxViews, options.MaxQueries)
		o.settings, o.dns = s, d
	}
	return o.adoptJournalRoots(disk)
}

// adoptJournalRoots applies a changed root set in place, keeping every receipt:
// the new roots are added to the protected zones (recorded ones stay, views
// were admitted against them) and the journal records the running roots with
// the next save. Roots the live state cannot take keep the recorded ones, logged
// once, so the owner never goes dark over them.
func (o *DNSOwner) adoptJournalRoots(disk *dnsOwnerDisk) error {
	if slices.Equal(disk.Roots, o.options.Roots) {
		logsub.ClearChanged(logsub.DNS, "owner-roots")
		return nil
	}
	d, err := o.dns.AddProtected(o.options.Roots)
	if err == nil {
		var raw json.RawMessage
		if raw, err = d.Encode(); err == nil {
			d, err = DecodeDNSManager(raw)
		}
	}
	if err != nil {
		logsub.Changed(logsub.DNS, "owner-roots", "DNS owner keeps the recorded roots %q, running options ask %q: %v", disk.Roots, o.options.Roots, err)
		o.options.Roots = slices.Clone(disk.Roots)
		return nil
	}
	logsub.ClearChanged(logsub.DNS, "owner-roots")
	logsub.Infof(logsub.DNS, "DNS owner roots changed from %q to %q; receipts and views are kept", disk.Roots, o.options.Roots)
	o.dns = d
	return nil
}

// resizeDNSLimits builds the settings and DNS manager for new limits and
// proves them with the same encode/decode the journal uses; nothing is kept
// on failure.
func resizeDNSLimits(m Settings, d DNSManager, maxViews, maxQueries int) (Settings, DNSManager, error) {
	s2, err := m.Resize(maxViews, maxQueries)
	if err != nil {
		return m, d, fmt.Errorf("settings do not fit: %w", err)
	}
	d2, err := d.Resize(maxViews, maxQueries)
	if err != nil {
		return m, d, err
	}
	rs, err := s2.Encode()
	if err != nil {
		return m, d, err
	}
	rd, err := d2.Encode()
	if err != nil {
		return m, d, err
	}
	if s2, err = DecodeSettings(rs); err != nil {
		return m, d, err
	}
	if d2, err = DecodeDNSManager(rd); err != nil {
		return m, d, err
	}
	return s2, d2, nil
}

func (o *DNSOwner) save(m Settings, d DNSManager, stopped bool) error {
	s, err := m.Encode()
	if err != nil {
		return err
	}
	raw, err := d.Encode()
	if err != nil {
		return err
	}
	disk := dnsOwnerDisk{Schema: 1, Cluster: o.options.Cluster, Owner: m.owner, Boot: o.boot, Stopped: stopped, Settings: s, DNS: raw, Roots: o.options.Roots, Process: &o.process, Limits: &dnsLimits{Version: dnsLimitsVersion, MaxViews: d.maxViews, MaxQueries: d.maxQueries}}
	for _, b := range o.bridges {
		disk.Bridges = append(disk.Bridges, b)
	}
	slices.SortFunc(disk.Bridges, func(a, b dnsBridgeReceipt) int {
		if a.Group < b.Group {
			return -1
		}
		if a.Group > b.Group {
			return 1
		}
		return 0
	})
	value, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	if err = o.db.Write(map[string][]byte{"dns-owner": value}); err != nil {
		o.failed = true
		o.lastErr = err
		return err
	}
	o.settings, o.dns = m, d
	return nil
}

// keep makes m and d the owner's state without writing the journal. Only for
// changes that a restart does not need (the forward cache); everything else
// goes through save.
func (o *DNSOwner) keep(m Settings, d DNSManager) {
	o.settings, o.dns = m, d
}

func (o *DNSOwner) proof(step SettingsStep) SettingsProof {
	p := SettingsProof{Cluster: o.settings.cluster, Owner: o.settings.owner, Boot: o.boot, Action: step.Action, Key: step.Key, Group: step.Group, Operation: step.Operation.ID, Kind: step.Operation.Kind, Generation: step.Operation.Target.Generation, Spec: step.Operation.Target.Spec, Outcome: reconcile.EffectApplied, Synced: true, NoPending: true}
	if step.Operation.Kind == reconcile.Remove {
		p.Gone = true
		p.OldAdmissionStopped = step.Action == SettingsActivate
	} else if step.Action == SettingsPrepare {
		p.Inactive = true
	} else {
		p.Serving = true
		p.OldAdmissionStopped = true
	}
	p.Signature = ed25519.Sign(o.options.Key, SettingsProofBytes(p))
	return p
}

// A second private durable identity prevents losing the journal from turning
// an existing Bridge consumer into a fresh owner. Failure leaves the intent;
// recovery must inspect it, never silently reset the DB.
// errDNSOwnerMarker: the journal's owner marker names another cluster or owner.
var errDNSOwnerMarker = errors.New("DNS owner marker names another cluster or owner")

func dnsOwnerIdentity(path string, cluster, owner [32]byte) error {
	if !filepath.IsAbs(path) {
		return ErrLease
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	want := hex.EncodeToString(cluster[:]) + "/" + hex.EncodeToString(owner[:])
	marker := path + ".owner"
	fd, err := unix.Open(marker, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err == nil {
		f := os.NewFile(uintptr(fd), marker)
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != int64(len(want)) {
			return errors.Join(e, ErrLease)
		}
		raw := make([]byte, len(want))
		_, e = f.ReadAt(raw, 0)
		if e != nil {
			return errors.Join(e, ErrLease)
		}
		if string(raw) != want {
			return fmt.Errorf("%w: %w", errDNSOwnerMarker, ErrLease)
		}
		_, e = os.Lstat(path)
		return e
	}
	if !errors.Is(err, unix.ENOENT) {
		return err
	}
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return ErrLease
	}
	fd, err = unix.Open(marker, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), marker)
	_, err = f.WriteString(want)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Apply connects one exact current DNS target. Disabled/serial retirement and
// unclean recovery are deliberately not reported as implemented by this path.
func (o *DNSOwner) Apply(ctx context.Context, tenant, id string) (err error) {
	phase := "current"
	defer func() {
		if err != nil {
			err = fmt.Errorf("DNS apply %s: %w", phase, err)
		}
	}()

	o.effects.Lock()
	defer o.effects.Unlock()
	o.mu.Lock()
	before := o.dns.Applied(tenant, id)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.dns.Applied(tenant, id) != before {
			if o.viewChanged == nil {
				o.viewChanged = map[string]time.Time{}
			}
			o.viewChanged[tenant+"/"+id] = time.Now()
		}
	}()
	p, err := o.options.Current(ctx, tenant, id)
	if err != nil {
		return err
	}
	if p.Config.Tenant != tenant || p.Config.ID != id || !p.Config.Enabled || p.Authority.cluster != o.options.Cluster {
		return ErrLease
	}
	if err = o.options.Permit(ctx, p); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || o.failed {
		return errors.Join(ErrLease, o.lastErr)
	}
	if p.MaxConnections < 1 || p.MaxConnections > o.options.MaxConnections {
		return ErrLease
	}
	phase = "policy"
	protected, err := o.dns.ProtectZones(p.ProtectedZones)
	if err != nil {
		return err
	}
	if err = o.save(o.settings, protected, false); err != nil {
		return err
	}
	local, ok := source(p.Networks, o.options.Cluster, tenant, p.Config.Network, p.Config.Pool)
	if !ok || local.Owner != o.settings.owner {
		return ErrLease
	}
	projection, err := buildDNS(p.Catalog, p.Networks, p.Authority, p.Actor, p.Config)
	if err != nil {
		return errors.Join(err, ErrLease)
	}
	ref, ok := referenceForProjection(p.Authority, projection)
	if !ok {
		return ErrLease
	}
	consumer := "dns/" + hex.EncodeToString(ref.ID[:])
	phase = "bridge"
	lease, err := o.options.Network.Acquire(ctx, p.Bridge, consumer, p.BridgeGeneration)
	if err != nil {
		return err
	}
	matchingPool := false
	for _, pool := range lease.Spec.Pools {
		matchingPool = matchingPool || pool.Prefix == local.Prefix && pool.Gateway == local.Gateway && pool.MTU == local.MTU
	}
	// Authority/referenceForProjection already fences the logical network
	// generation. The actual Bridge lease is fenced by its separate native
	// journal generation, which may originate from a different FSM counter.
	if lease.Key != p.Bridge || lease.Pin.Generation != p.BridgeGeneration || lease.Spec.Network != local.Network || !matchingPool {
		return ErrLease
	}
	binding, err := o.options.Network.ServiceBinding(ctx, lease)
	if err != nil {
		return err
	}
	native := NativeScope{binding.Namespace(), binding.Interface()}
	intent, err := o.dnsSettingsScope(native)
	if err != nil {
		return err
	}
	target, err := DNSSettings(p.Catalog, p.Networks, p.Authority, p.Actor, p.Config, intent)
	if err != nil {
		return err
	}
	phase = "desired"
	m, err := o.settings.Desired(p.Catalog, p.Networks, p.Authority, p.Actor, o.settings.Status(target.key).Desired, target)
	if err != nil {
		return err
	}
	phase = "stage"
	m, slotID, err := m.Stage(p.Catalog, p.Networks, p.Authority, target.key)
	if err != nil {
		return err
	}
	groupID := m.slots[slotID].Group
	receipt, err := o.boundDNSBridge(m.groups[groupID], lease, native, binding.Index())
	if err != nil {
		return err
	}
	o.bridges[groupID] = receipt
	if err = o.save(m, o.dns, false); err != nil {
		return err
	}
	// Persist original preparation, then dispatch, then bind/read-back. An
	// uncertain effect retains that same operation and the durable Bridge pin.
	phase = "native-prepare"
	g := o.settings.groups[groupID]
	stopped := false
	if socket := o.sockets[groupID]; socket != nil {
		socket.mu.Lock()
		stopped = socket.closed
		socket.mu.Unlock()
	}
	if g.State.Pending != nil || !g.State.Applied.Present {
		var op *reconcile.Operation
		if g.State.Pending != nil {
			op = g.State.Pending
		} else {
			m, op, err = o.settings.PlanGroup(groupID)
			if err != nil {
				return err
			}
			if err = o.save(m, o.dns, false); err != nil {
				return err
			}
		}
		if op == nil {
			return ErrLease
		}
		step := SettingsStep{SettingsPrepare, target.key, groupID, *op}
		if step.Operation.Kind != reconcile.Apply {
			return ErrLease
		}
		if step.Operation.Phase == reconcile.Prepared {
			m, err = o.settings.Dispatch(p.Catalog, p.Networks, p.Authority, step)
			if err != nil {
				return err
			}
			if err = o.save(m, o.dns, false); err != nil {
				return err
			}
		}
		if err = o.options.Permit(ctx, p); err != nil {
			return err
		}
		if err = o.prepare(ctx, groupID, binding, local.Gateway, tenant, id); err != nil {
			return err
		}
		m, err = o.settings.Observe(o.proof(step))
		if err != nil {
			return err
		}
		if err = o.save(m, o.dns, false); err != nil {
			return err
		}
	} else if o.sockets[groupID] == nil || stopped {
		if err = o.options.Permit(ctx, p); err != nil {
			return err
		}
		if err = o.prepare(ctx, groupID, binding, local.Gateway, tenant, id); err != nil {
			return err
		}
		if g.Proof == nil {
			return ErrLease
		}
		proof := *g.Proof
		proof.Boot = o.boot
		proof.Signature = ed25519.Sign(o.options.Key, SettingsProofBytes(proof))
		m, err = o.settings.Revalidate(proof)
		if err != nil {
			return err
		}
		if err = o.save(m, o.dns, false); err != nil {
			return err
		}
	}
	phase = "native-switch"
	var op *reconcile.Operation
	if err = o.options.Permit(ctx, p); err != nil {
		return err
	}
	o.sockets[groupID].start()
	scope := o.settings.scopes[target.key]
	if scope.Switch.Pending != nil {
		op = scope.Switch.Pending
	} else {
		m, op, err = o.settings.PlanSwitch(p.Catalog, p.Networks, p.Authority, target.key)
		if err != nil {
			return err
		}
		if err = o.save(m, o.dns, false); err != nil {
			return err
		}
	}
	if op != nil {
		step := SettingsStep{SettingsActivate, target.key, 0, *op}
		if op.Kind != reconcile.Apply {
			return ErrLease
		}
		if op.Phase == reconcile.Prepared {
			m, err = o.settings.Dispatch(p.Catalog, p.Networks, p.Authority, step)
			if err != nil {
				return err
			}
			if err = o.save(m, o.dns, false); err != nil {
				return err
			}
		}
		o.sockets[groupID].start()
		// Admission holds this same mutex, so the old target cannot acquire new
		// users between positive switch evidence and atomic publication below.
		m, err = o.settings.Observe(o.proof(step))
		if err != nil {
			return err
		}
		if err = o.save(m, o.dns, false); err != nil {
			return err
		}
	} else if scope.Proof != nil {
		proof := *scope.Proof
		proof.Boot = o.boot
		proof.Signature = ed25519.Sign(o.options.Key, SettingsProofBytes(proof))
		m, err = o.settings.Revalidate(proof)
		if err != nil {
			return err
		}
		if err = o.save(m, o.dns, false); err != nil {
			return err
		}
	}
	phase = "publish"
	if o.dns.Applied(tenant, id) != p.Config.Source {
		m, d, e := o.settings.PublishDNS(p.Catalog, p.Networks, p.Authority, o.dns, p.Actor, target.key, o.holdClock())
		if e != nil {
			return e
		}
		if err = o.save(m, d, false); err != nil {
			return err
		}
	}
	o.sockets[groupID].start()
	return nil
}

func (o *DNSOwner) origin(ctx context.Context, p DNSOwnerPolicy, b *network.ServiceBinding, peer netip.Addr) (network.Allocation, error) {
	found, known := p.Authority.book.AllocationAt(peer)
	if !known || o.options.Workload == nil {
		return found, ErrLease
	}
	owners := []*workload.Manager{o.options.Workload}
	if o.options.Workloads != nil {
		owners = o.options.Workloads()
	}
	for _, tasks := range owners {
		if tasks == nil {
			continue
		}
		for _, key := range tasks.Keys() {
			if !strings.HasPrefix(found.Endpoint, key+"/") {
				continue
			}
			r, err := tasks.View(key)
			if err != nil || r.State.Pending != nil || r.State.Applied.Generation != found.Generation {
				continue
			}
			s, err := workload.DecodeContainer(r.State.Applied.Spec)
			if err != nil || !slices.ContainsFunc(s.Networks(), func(a workload.TaskAttachment) bool {
				return a.Bridge == b.Lease().Key && a.BridgeGeneration == b.Lease().Pin.Generation && (a.IPv4 == peer || a.IPv6 == peer)
			}) {
				continue
			}
			native, running, err := tasks.CachedNetworkIdentity(ctx, key, found.Generation)
			if err != nil || !running {
				return found, errors.Join(err, ErrLease)
			}
			if err = b.HasEndpoint(ctx, native, peer); err != nil {
				return found, err
			}
			return found, nil
		}
	}
	return found, ErrLease
}

// attempt answers a query from what the node holds now. wait says why the
// same query may be answered a moment later; stage names where it failed.
func (o *DNSOwner) attempt(ctx context.Context, g *dnsSocketGroup, peer netip.Addr, raw []byte, tcp bool, deadline time.Time, later func() bool) (wire []byte, release func(), wait dnsWait, stage string, failure error) {
	started := time.Now()
	var policyTime, originTime, waitTime, acquireTime, saveTime, answerTime time.Duration
	stage = "policy"
	defer func() {
		if elapsed := time.Since(started); elapsed >= 200*time.Millisecond {
			logsub.WarnEvery(logsub.DNS, "query-slow", 10*time.Second, "DNS query slow: elapsed=%s policy=%s origin=%s lock_wait=%s acquire=%s save=%s answer=%s stage=%s failed=%t", elapsed, policyTime, originTime, waitTime, acquireTime, saveTime, answerTime, stage, failure != nil)
		}
	}()
	p, err := o.policy(ctx, g.tenant, g.id)
	policyTime = time.Since(started)
	if err != nil {
		return nil, nil, dnsWait{reason: "the committed DNS policy cannot be read"}, stage, err
	}
	timeout := p.RequestTimeout
	if timeout == 0 {
		timeout = time.Duration(p.Config.QuerySeconds) * time.Second
	}
	if timeout <= 0 || timeout > time.Duration(p.Config.QuerySeconds)*time.Second {
		return nil, nil, wait, stage, ErrLease
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	stage = "origin"
	at := time.Now()
	// The proof may wait for the engine: not past the query's own hold.
	proof, proved := context.WithDeadline(ctx, deadline)
	a, err := o.origin(proof, p, g.binding, peer)
	proved()
	originTime = time.Since(at)
	if err != nil {
		cancel()
		wait.endpoint = a.Endpoint
		if o.ownTask(a.Endpoint) {
			wait.reason = "its container is not proven"
		}
		return nil, nil, wait, stage, err
	}
	stage = "admission"
	at = time.Now()
	o.mu.Lock()
	waitTime = time.Since(at)
	at = time.Now()
	if o.closed || o.failed || o.sockets[g.group] != g {
		o.mu.Unlock()
		cancel()
		return nil, nil, dnsWait{endpoint: a.Endpoint}, stage, ErrLease
	}
	// The view this node applied answers until the next one is published
	// here; the committed state still refuses what is being taken away.
	if o.dns.Applied(g.tenant, g.id) == 0 {
		o.mu.Unlock()
		cancel()
		return nil, nil, dnsWait{a.Endpoint, "the node has not applied a DNS view"}, stage, ErrLease
	}
	protected, err := o.dns.ProtectZones(p.ProtectedZones)
	if err != nil {
		o.mu.Unlock()
		cancel()
		return nil, nil, dnsWait{endpoint: a.Endpoint}, stage, err
	}
	m, d, h, err := o.settings.AcquireDNS(p.Catalog, p.Networks, p.Authority, protected, g.tenant, g.id, a, raw, o.clock())
	acquireTime = time.Since(at)
	if err != nil {
		o.mu.Unlock()
		cancel()
		wait.endpoint = a.Endpoint
		if errors.Is(err, ErrProtocol) || errors.Is(err, ErrLease) {
			wait.reason = "the applied DNS view is not current for it"
		}
		return nil, nil, wait, stage, err
	}
	// The query's pin is held by this very process: a restart is itself the
	// proof that it ended, and recovery returns whatever pin an older save
	// still carries. So the pin stays in memory; any later save (apply,
	// retire, close) writes the live pins with the rest of the state.
	at = time.Now()
	o.keep(m, d)
	saveTime = time.Since(at)
	at = time.Now()
	result, err := o.dns.AnswerShort(p.Catalog, p.Networks, p.Authority, h.Query, raw, o.clock(), p.Upstreams, o.options.ShortNames != nil && o.options.ShortNames(), p.Unavailable)
	answerTime = time.Since(at)
	wait.endpoint = a.Endpoint
	behind := o.dns.Applied(g.tenant, g.id) != p.Config.Source
	switch {
	case behind && err == nil && missedName(raw, result):
		wait.reason = "the name may be in the committed view this node has not applied"
	case errors.Is(err, ErrProtocol):
		wait.reason = "the applied DNS view is not current for it"
	case err == nil && result.Response != nil && result.Response.Rcode == dns.RcodeServerFailure && time.Since(o.viewChanged[g.tenant+"/"+g.id]) < originHold:
		// An address of the name is gone and the view was just replaced.
		wait.reason = "the name's address changed with the DNS view just now"
	}
	o.mu.Unlock()
	finish := func() {
		started := time.Now()
		defer func() {
			if elapsed := time.Since(started); elapsed >= 200*time.Millisecond {
				logsub.Infof(logsub.DNS, "DNS query release slow: elapsed=%s", elapsed)
			}
		}()
		defer cancel()
		o.mu.Lock()
		defer o.mu.Unlock()
		proof, e := o.settings.UseFacts(h.Runtime)
		if e == nil {
			proof.Synced = true
			proof.Stopped = true
			proof.NoPending = true
			proof.Signature = ed25519.Sign(o.options.Key, SettingsUseCloseBytes(proof))
			m, d, e = o.settings.ReleaseDNS(o.dns, h, o.holdClock(), proof)
		}
		if e == nil {
			o.keep(m, d) // see query: the pin never needs the journal
		}
		if e != nil {
			o.failed = true
			o.lastErr = e
		}
	}
	if err == nil && waitsBeforeForward(wait, result, later) {
		return nil, finish, wait, stage, errDNSNotYet
	}
	if err == nil && result.Forward != nil {
		result.Response, err = o.forward(ctx, p, *result.Forward)
	}
	if err != nil {
		failure, stage = err, "answer/forward"
		request, e := DecodeDNSQuery(raw, 4096)
		if e != nil {
			return nil, finish, wait, stage, e
		}
		response := new(dns.Msg)
		response.SetReply(request)
		response.Rcode = dns.RcodeServerFailure
		result.Response = response
	}
	if err == nil && o.options.Answered != nil && result.Response != nil {
		o.options.Answered(peer, result.Response)
	}
	wire, err = EncodeDNSReply(raw, result.Response, tcp, p.Config.MaxResponseBytes)
	if err != nil {
		return wire, finish, wait, "encoding", err
	}
	if failure != nil {
		// The client gets SERVFAIL; the failure is still counted.
		o.queryFailure(stage, failure)
	}
	return wire, finish, wait, stage, nil
}

// ownTask says whether endpoint is an attachment of a Task of this node.
func (o *DNSOwner) ownTask(endpoint string) bool {
	if endpoint == "" || o.options.Workload == nil {
		return false
	}
	owners := []*workload.Manager{o.options.Workload}
	if o.options.Workloads != nil {
		owners = o.options.Workloads()
	}
	for _, tasks := range owners {
		if tasks != nil && slices.ContainsFunc(tasks.Keys(), func(key string) bool { return strings.HasPrefix(endpoint, key+"/") }) {
			return true
		}
	}
	return false
}

// originHold is how long one query waits for what a container that has just
// started still lacks, looked at again every originRetry; maxHeldQueries bounds
// how many of one endpoint wait at once.
const (
	originHold     = 3500 * time.Millisecond
	originRetry    = 100 * time.Millisecond
	maxHeldQueries = 8
)

// dnsWait is why an attempt's query may be answered a moment later.
type dnsWait struct{ endpoint, reason string }

// query answers raw, and waits up to originHold, counted from its arrival,
// where the answer is only not there yet: the engine's resolver, which asks for
// the container, turns silence into SERVFAIL after its own 4 s. A Task of this
// node gets SERVFAIL from here then. o.mu is not held while waiting.
func (o *DNSOwner) query(ctx context.Context, g *dnsSocketGroup, peer netip.Addr, raw []byte, tcp bool) ([]byte, func(), error) {
	var wire []byte
	var release func()
	var stage string
	var last dnsWait
	held := ""
	defer func() {
		if held != "" {
			o.unhold(held)
		}
	}()
	deadline := time.Now().Add(originHold)
	// later says whether this query is looked at again, and takes its place
	// among the waiting ones.
	later := func() bool {
		if time.Until(deadline) <= originRetry {
			return false
		}
		if held == "" && o.hold(peer.String()) {
			held = peer.String()
		}
		return held != ""
	}
	err := retryFor(ctx, originHold, originRetry, func() (bool, error) {
		if release != nil {
			release()
		}
		var wait dnsWait
		var err error
		wire, release, wait, stage, err = o.attempt(ctx, g, peer, raw, tcp, deadline, later)
		if wait.endpoint == "" {
			wait.endpoint = last.endpoint
		}
		last = wait
		if wait.reason == "" {
			return false, err
		}
		if !later() {
			return false, err
		}
		logsub.Changed(logsub.DNS, "hold/"+g.tenant+"/"+g.id+"/"+wait.reason, "DNS query on network %s/%s waits: %s", g.tenant, g.id, wait.reason)
		return true, err
	})
	if err == nil {
		return wire, release, nil
	}
	o.queryFailure(stage, err)
	logsub.Changed(logsub.DNS, "refused/"+g.tenant+"/"+g.id+"/"+stage, "DNS query on network %s/%s not answered at %s: %v", g.tenant, g.id, stage, err)
	if o.ownTask(last.endpoint) {
		if failed, e := serverFailure(raw, tcp); e == nil {
			return failed, release, nil
		}
	}
	return wire, release, err
}

var errDNSNotYet = errors.New("the DNS query is not answerable yet")

// waitsBeforeForward says whether a name that may still appear in the cluster
// is looked at again instead of being asked outside: it goes outside once, on
// the last look.
func waitsBeforeForward(wait dnsWait, result DNSResult, later func() bool) bool {
	return wait.reason != "" && result.Forward != nil && later()
}

// forget drops what is remembered of a network for its queries. o.mu is held.
func (o *DNSOwner) forget(tenant, id string) {
	delete(o.policies, tenant+"/"+id)
	delete(o.viewChanged, tenant+"/"+id)
}

// missedName says whether result found nothing for the name in the cluster: it
// does not exist, or a single label name, which only the cluster can know, is
// about to be asked outside.
func missedName(raw []byte, result DNSResult) bool {
	if result.Response != nil {
		return result.Response.Rcode == dns.RcodeNameError
	}
	request, err := DecodeDNSQuery(raw, 4096)
	return err == nil && result.Forward != nil && dns.CountLabel(request.Question[0].Name) == 1
}

func (o *DNSOwner) overLimit() {
	logsub.WarnEvery(logsub.DNS, "query-limit", 10*time.Second, "DNS query dropped: %d queries are in work, the node's limit", cap(o.requests))
}

func serverFailure(raw []byte, tcp bool) ([]byte, error) {
	request, err := DecodeDNSQuery(raw, 4096)
	if err != nil {
		return nil, err
	}
	response := new(dns.Msg)
	response.SetReply(request)
	response.Rcode = dns.RcodeServerFailure
	return EncodeDNSReply(raw, response, tcp, 512)
}

// readPolicy is a network's last policy that could be read.
type readPolicy struct {
	policy DNSOwnerPolicy
	at     time.Time
}

// policyKept is how long the last read policy answers while the committed one
// cannot be read, as while the state is between two settled ones.
const policyKept = 15 * time.Second

func (o *DNSOwner) policy(ctx context.Context, tenant, id string) (DNSOwnerPolicy, error) {
	p, err := o.options.Current(ctx, tenant, id)
	key := tenant + "/" + id
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil {
		if o.policies == nil {
			o.policies = map[string]readPolicy{}
		}
		for other, read := range o.policies {
			if time.Since(read.at) >= policyKept {
				delete(o.policies, other)
			}
		}
		o.policies[key] = readPolicy{p, time.Now()}
		return p, nil
	}
	last, ok := o.policies[key]
	if !ok || time.Since(last.at) >= policyKept || ctx.Err() != nil {
		return p, err
	}
	logsub.Changed(logsub.DNS, "policy/"+key, "DNS queries on network %s answer from the last read policy: %v", key, err)
	return last.policy, nil
}

func (o *DNSOwner) hold(endpoint string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	// Waiting queries keep their share of the node's query limit: the rest
	// stays for the queries that can be answered now.
	if o.held[endpoint] >= maxHeldQueries || o.holding >= max(cap(o.requests)/4, 1) {
		return false
	}
	o.holding++
	if o.held == nil {
		o.held = map[string]int{}
	}
	o.held[endpoint]++
	return true
}

func (o *DNSOwner) unhold(endpoint string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.holding--
	if o.held[endpoint]--; o.held[endpoint] == 0 {
		delete(o.held, endpoint)
	}
}

// retryFor calls ask, and again every pause while it says so, until limit has
// passed or ctx ends. It returns the last call's error.
func retryFor(ctx context.Context, limit, pause time.Duration, ask func() (again bool, err error)) error {
	deadline := time.Now().Add(limit)
	for {
		again, err := ask()
		if !again || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// Query denials are expected for foreign/stale clients and never poison the
// owner or discard a durable query. Keep a bounded node-local diagnostic,
// without request names/bytes, so an admission failure is not a silent timeout.
func (o *DNSOwner) queryFailure(stage string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.queryFailures != ^uint64(0) {
		o.queryFailures++
	}
	message := err.Error()
	if len(message) > 256 {
		message = message[:256]
	}
	o.lastQueryError = stage + ": " + message
}

func (o *DNSOwner) forward(ctx context.Context, p DNSOwnerPolicy, plan DNSForward) (*dns.Msg, error) {
	var last error
	for _, peer := range plan.Upstreams() {
		exchange, err := plan.Exchange(peer, dns.Id())
		if err != nil {
			return nil, err
		}
		request, err := exchange.Request()
		if err != nil {
			return nil, err
		}
		for _, tcp := range []bool{false, true} {
			response, err := exchangeDNSUpstream(ctx, peer, request, tcp, plan.maxBytes)
			if err != nil {
				last = err
				break
			}
			if response.Truncated && !tcp {
				continue
			}
			raw, err := response.Pack()
			if err != nil {
				return nil, err
			}
			current, err := o.options.Current(ctx, p.Config.Tenant, p.Config.ID)
			if err != nil {
				return nil, err
			}
			o.mu.Lock()
			protected, e := o.dns.ProtectZones(current.ProtectedZones)
			if e != nil {
				o.mu.Unlock()
				return nil, e
			}
			d, result, err := protected.CompleteForward(current.Catalog, current.Networks, current.Authority, exchange, peer, raw, o.clock())
			// A completed forward only adds a cache entry (and the zones
			// protected on the way). The cache is never needed after a
			// restart and the next real save carries it, so the journal is
			// not rewritten for it: one query used to cost a full encode
			// and a synchronous write here.
			o.keep(o.settings, d)
			o.mu.Unlock()
			return result, err
		}
	}
	return nil, errors.Join(ErrProtocol, last)
}

type DNSOwnerStatus struct {
	Settings        SettingsStatus
	Views           []DNSViewStatus
	Queries         int
	Sockets         int
	Stopped, Failed bool
	Ready           bool
	QueryFailures   uint64 `json:",omitempty"`
	LastQueryError  string `json:",omitempty"`
}

func (o *DNSOwner) Status(tenant, id string) DNSOwnerStatus {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := "dns/" + dnsKey(tenant, id)
	ready := false
	if slot, ok := o.settings.slots[o.settings.scopes[key].Current]; ok {
		if g := o.sockets[slot.Group]; g != nil {
			g.mu.Lock()
			ready = g.started && !g.closed && !o.closed && !o.failed
			g.mu.Unlock()
		}
	}
	views := o.dns.Views()
	queries := 0
	views = slices.DeleteFunc(views, func(view DNSViewStatus) bool {
		if view.Tenant != tenant || view.Service != id {
			return true
		}
		queries += view.Queries
		return false
	})
	sockets := 0
	for _, group := range o.sockets {
		if group.tenant == tenant && group.id == id {
			sockets++
		}
	}
	return DNSOwnerStatus{Settings: o.settings.Status(key), Views: views, Queries: queries, Sockets: sockets, Stopped: o.closed, Failed: o.failed, Ready: ready, QueryFailures: o.queryFailures, LastQueryError: o.lastQueryError}
}

// Inspect proves the current original Bridge/interface still exists. Stored
// Applied or an open but orphaned FD alone is not a fresh native observation.
func (o *DNSOwner) Inspect(ctx context.Context, tenant, id string) (DNSOwnerStatus, error) {
	status := o.Status(tenant, id)
	if !status.Ready {
		return status, ErrLease
	}
	o.mu.Lock()
	slot := o.settings.slots[o.settings.scopes["dns/"+dnsKey(tenant, id)].Current]
	g := o.sockets[slot.Group]
	o.mu.Unlock()
	if g == nil {
		return status, ErrLease
	}
	if err := g.binding.Check(ctx); err != nil {
		return status, err
	}
	return o.Status(tenant, id), nil
}

func (o *DNSOwner) Close() error {
	o.effects.Lock()
	defer o.effects.Unlock()
	o.mu.Lock()
	if o.closed {
		err := o.lastErr
		o.mu.Unlock()
		return err
	}
	o.closed = true
	o.cancel()
	groups := make([]*dnsSocketGroup, 0, len(o.sockets))
	for _, g := range o.sockets {
		groups = append(groups, g)
	}
	o.mu.Unlock()
	var err error
	for _, g := range groups {
		err = errors.Join(err, g.close())
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.dns.Queries()) != 0 || o.failed {
		err = errors.Join(err, ErrLease, o.lastErr)
	}
	if err == nil {
		err = o.save(o.settings, o.dns, true)
	}
	o.lastErr = errors.Join(err, o.db.Close())
	return o.lastErr
}
