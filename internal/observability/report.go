// SPDX-License-Identifier: Apache-2.0

// Package observability contains public measurements, never admission or
// execution authority. Node reports use the existing authenticated SFCP path.
package observability

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/schema"
	"math"
	"net/netip"
	"slices"
	"strings"
	"unicode"
)

const MaxAge = uint64(120_000) // report timestamps/freshness use Unix milliseconds
const MaxReportBytes = 60 << 10

// The fixed transit lines of Host.Transit.
const (
	TransitOff = "transit off: no permit book"
	TransitOn  = "transit on"
)

var ErrReport = errors.New("invalid node observation")

type Host struct {
	RuntimeEnabled bool
	Version        string
	// Features are the names of the build's features (buildinfo feature
	// table of its major); empty for the major's baseline.
	Features    []string `json:",omitempty"`
	CPUCapacity uint64   // nanocores, physical host logical processors
	CPUUsed     *uint64  `json:",omitempty"`
	// CPUSteal is CPU time the hypervisor gave other guests while this
	// server had work (shared VPS), in nanocores. It is not in CPUUsed.
	CPUSteal                *uint64 `json:",omitempty"`
	MemoryTotal, MemoryUsed *uint64 `json:",omitempty"`
	ModuleReady             bool
	// Unready says why ModuleReady is false, in fixed codes only: the error
	// text may hold secrets and stays in the daemon log.
	Unready *Unready `json:",omitempty"`
	// TunnelWaits names managed TUN networks whose path this server cannot
	// open yet, with a fixed-format reason (never peer data or secrets).
	TunnelWaits []TunnelWait `json:",omitempty"`
	// VolumeWaits names running containers whose volume disk this server
	// no longer has, or has back and serves only after a restart. Sent only
	// while the cluster has app-volume-wait: older readers refuse it.
	VolumeWaits []VolumeWait `json:",omitempty"`
	// ClusterApps are the cluster apps this server's node.yaml turns on
	// (devel/design/cluster-apps.md), with their container's state.
	ClusterApps []ClusterApp `json:",omitempty"`
	// Fetches answer for the app waves that wait for this server to have
	// their images before they stop the old containers.
	Fetches []ImageFetch `json:",omitempty"`
	// Pulls are the images this server gets while it makes a container,
	// with how far each is (member feature image-progress).
	Pulls []ImagePull `json:",omitempty"`
	// Build says whether this server runs image builds. Absent means an
	// older daemon that did not say.
	Build *Build `json:",omitempty"`
	// ForwardBlocks are other firewalls' tables on this server that can stop
	// forwarded packets (containers, TUN networks), such as a forward policy
	// drop Docker left behind. sfcd only warns (devel/design/node-firewall.md).
	ForwardBlocks []ForwardBlock `json:",omitempty"`
	// Transit is the node's transit state in one fixed line (the Transit*
	// constants): "transit off: no permit book" while no permit source has
	// turned transit on, so an unfinished feature is not read as broken.
	Transit string `json:",omitempty"`
	// RootTenants is this server's node.yaml containers.root: the tenants
	// it lets run root-mode containers, or ["*"] for all. Empty: none.
	RootTenants []string `json:",omitempty"`
	// StartTries says how often containers the engine stopped were started.
	StartTries *StartTries `json:",omitempty"`
	// WebDaemon is the server's sfwd, on a server that runs one.
	WebDaemon *WebDaemon `json:",omitempty"`
	// Pause says how far a paused server is with stopping what it runs.
	Pause *PauseProgress `json:",omitempty"`
}

// WebDaemon says whether sfwd is there. Seen (Unix seconds) is set only
// while it is not: a time that moved while it is there would make a new
// report every round.
type WebDaemon struct {
	Up      bool
	Version string `json:",omitempty"`
	Seen    uint64 `json:",omitempty"`
}

// The codes of a VolumeWait.
const (
	VolumeRemoved = "REMOVED" // the disk is not there
	VolumeBack    = "BACK"    // the disk is back; a restart uses it again
	// VolumeNoFolder: a volume being registered names a folder this server
	// does not have. The row has no App and no Task.
	VolumeNoFolder = "NO_FOLDER"
)

// MaxVolumeWaits bounds a report's VolumeWaits.
const MaxVolumeWaits = 32

// VolumeWait is one volume, and for a disk the running task that uses it. No path and no error
// text: those stay in the server's log.
type VolumeWait struct {
	Tenant, App, Task, Volume, Code string
}

// CompareVolumeWaits orders a report's rows.
func CompareVolumeWaits(a, b VolumeWait) int {
	return cmp.Or(strings.Compare(a.Tenant, b.Tenant), strings.Compare(a.App, b.App), strings.Compare(a.Task, b.Task), strings.Compare(a.Volume, b.Volume))
}

// Valid reports whether a report may carry w. A sender leaves out a row
// that is not: one bad row would cost it the whole report.
func (w VolumeWait) Valid() bool {
	if !lifecycle.ValidID(w.Tenant) || w.Volume == "" || len(w.Volume) > 128 || len(w.Task) > 256 || strings.ContainsAny(w.Task+w.Volume, "\x00\r\n") {
		return false
	}
	switch w.Code {
	case VolumeRemoved, VolumeBack:
		return lifecycle.ValidID(w.App) && w.Task != ""
	case VolumeNoFolder:
		return w.App == "" && w.Task == ""
	}
	return false
}

func validVolumeWaits(rows []VolumeWait) bool {
	if len(rows) > MaxVolumeWaits {
		return false
	}
	for i, w := range rows {
		if !w.Valid() || i > 0 && CompareVolumeWaits(rows[i-1], w) >= 0 {
			return false
		}
	}
	return true
}

// PauseProgress counts a node pause; absent when the server is not paused.
type PauseProgress struct {
	Revision       uint64
	Done           bool
	Stopped, Total int
}

// validRootTenants: at most 256 tenant names, or "*" alone.
func validRootTenants(v []string) bool {
	if len(v) > 256 || slices.Contains(v, "*") && len(v) != 1 {
		return false
	}
	for _, t := range v {
		if t == "*" {
			continue
		}
		if t == "" || len(t) > 63 || t[0] < 'a' || t[0] > 'z' {
			return false
		}
		for _, c := range t {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// ForwardBlock is one such table. Code is one of ForwardBlockCodes; Family
// is ip, ip6 or inet; Table and Chain are kernel names.
type ForwardBlock struct {
	Code, Family, Table, Chain string
}

// ForwardBlockCodes: FORWARD_POLICY_DROP (a forward-hook chain's policy is
// drop), FORWARD_RULE_DROP (it drops every packet with a rule that matches
// nothing), DOCKER_LEFTOVER (chains named DOCKER*).
var ForwardBlockCodes = []string{"FORWARD_POLICY_DROP", "FORWARD_RULE_DROP", "DOCKER_LEFTOVER"}

func (b ForwardBlock) valid() bool {
	name := func(s string) bool {
		if s == "" || len(s) > 64 {
			return false
		}
		for _, c := range s {
			if c <= ' ' || c > '~' {
				return false
			}
		}
		return true
	}
	return slices.Contains(ForwardBlockCodes, b.Code) && (b.Family == "ip" || b.Family == "ip6" || b.Family == "inet") && name(b.Table) && name(b.Chain)
}

// Unready is why a server is not ready. Reason is one of UnreadyReasons;
// Steps are the reconciliation steps that failed (MODULE_PASS_FAILED),
// and Since is when the failure began (Unix milliseconds; 0 when not
// tracked, as for HOST_READ_FAILED).
type Unready struct {
	Reason string
	Steps  []string `json:",omitempty"`
	Since  uint64
	// Peers are the servers the failed steps wait for: no session to them
	// could be opened (sfcp.PeerUnreachableError).
	Peers []string `json:",omitempty"`
	// Causes say what a failed step failed on: the tenant, app and task (or
	// the server) and a short code, so a reader sees "vt/vt-bk-pull ·
	// INVALID_IMAGE" without the server's log. Names and codes only; the
	// error text stays in the log. At most MaxCauses.
	Causes []Cause `json:",omitempty"`
}

// Cause is one failure inside a failed step. Empty fields are unknown.
type Cause struct {
	Step   string
	Code   string `json:",omitempty"`
	Tenant string `json:",omitempty"`
	App    string `json:",omitempty"`
	Task   string `json:",omitempty"`
	Node   string `json:",omitempty"`
}

// CodeDiskFull is the Cause code of a step that found its disk full.
const CodeDiskFull = "DISK_FULL"

// CodeVolumeUnavailable is the Cause code of a Task whose volume cannot be
// opened as the one it was registered as.
const CodeVolumeUnavailable = "VOLUME_UNAVAILABLE"

// CodeStorageRootUnavailable is the Cause code of a storage root whose disk
// is not there; Cause.Task names the root.
const CodeStorageRootUnavailable = "STORAGE_ROOT_UNAVAILABLE"

// The Cause codes of a container the Engine shows in a state no step of ours
// ends by itself.
const (
	CodeContainerPaused = "CONTAINER_PAUSED"
	CodeContainerDead   = "CONTAINER_DEAD"
)

// MaxCauses bounds Unready.Causes.
const MaxCauses = 16

// Valid reports whether c may be sent in a report.
func (c Cause) Valid() bool { return c.valid() }

// ValidCode reports whether s is a code Cause.Code accepts.
func ValidCode(s string) bool { return validCode(s) }

func (c Cause) valid() bool {
	if !validStep(c.Step) || c.Code != "" && !validCode(c.Code) || c.Node != "" && !validPeer(c.Node) {
		return false
	}
	for _, v := range []string{c.Tenant, c.App, c.Task} {
		if len(v) > 128 || strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return false
		}
	}
	return true
}

// validCode: an upper-case symbolic code (INVALID_IMAGE).
func validCode(s string) bool {
	if s == "" || len(s) > 48 {
		return false
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// UnreadyReasons: a reconciliation pass (or the event log it writes)
// failed, or the host could not be read. PEER_WAIT: every failed step only
// waits for another server (Peers) that cannot be reached.
var UnreadyReasons = []string{"MODULE_PASS_FAILED", "HOST_READ_FAILED", "PEER_WAIT"}

func (u Unready) valid() bool {
	if !slices.Contains(UnreadyReasons, u.Reason) || len(u.Steps) > 32 || len(u.Peers) > 32 || u.Reason == "PEER_WAIT" && len(u.Peers) == 0 {
		return false
	}
	for _, peer := range u.Peers {
		if !validPeer(peer) {
			return false
		}
	}
	for _, step := range u.Steps {
		if !validStep(step) {
			return false
		}
	}
	if len(u.Causes) > MaxCauses {
		return false
	}
	for _, c := range u.Causes {
		if !c.valid() {
			return false
		}
	}
	return true
}

// validPeer: a server id or name (lifecycle.ValidID grammar).
func validPeer(s string) bool {
	if nodeid.Text(s) {
		return true
	}
	if s == "" || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// validStep: a step name such as "node-storage" (lowercase, digits, '-').
func validStep(s string) bool {
	if s == "" || len(s) > 48 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Build is one server's image build capability. Reason is empty when
// Enabled, otherwise one of BuildReasons.
type Build struct {
	Enabled bool
	Reason  string `json:",omitempty"`
}

// BuildReasons are the fixed codes for a server that does not build:
// its engine serves no build API (Seafield features.buildkit: false), or
// its workload module is off.
var BuildReasons = []string{"ENGINE_BUILD_OFF", "WORKLOAD_OFF"}

func (b Build) valid() bool {
	if b.Enabled {
		return b.Reason == ""
	}
	return slices.Contains(BuildReasons, b.Reason)
}

type TunnelWait struct {
	Tenant, Network, Reason string
}

// ClusterApp is one cluster app on this server. State is one of ClusterAppStates;
// Reason is a fixed code (ClusterAppReasons), never Docker or provider text.
// Control is the image's control policy ("node-config": only node.yaml
// brings it up or down; any short id, so a new policy does not invalidate
// the report). Address is its sfc-system address.
type ClusterApp struct {
	Name, Control, Digest, State string
	// Image is the image's repository name (sfc/web) and Version the
	// release that built it ("" when the build did not pin one).
	Image    string           `json:",omitempty"`
	Version  string           `json:",omitempty"`
	Ports    []ClusterAppPort `json:",omitempty"`
	Address  string           `json:",omitempty"`
	Reason   string           `json:",omitempty"`
	Restarts uint64           `json:",omitempty"`
	// RunningOn: the server that runs this cluster app, when it is not
	// this one (State refused: only one server in the cluster runs it).
	RunningOn string `json:",omitempty"`
}

// ClusterAppPort is one port a cluster app listens on in its container.
type ClusterAppPort struct {
	Name     string
	Port     uint16
	Protocol string
}

// ClusterAppStates are the states a cluster app reports. image-not-found and
// image-mismatch say the cluster app image package is missing or broken;
// refused says another server runs it (RunningOn).
var ClusterAppStates = []string{"starting", "running", "restarting", "stopping", "exited", "failed", "image-not-found", "image-mismatch", "refused", "unknown"}

func (a ClusterApp) valid() bool {
	ok := lifecycle.ValidID(a.Name) && lifecycle.ValidID(a.Control) && len(a.Digest) <= 80 && !strings.ContainsAny(a.Digest, "\x00\r\n ") && slices.Contains(ClusterAppStates, a.State) && len(a.Reason) <= 64 && !strings.ContainsAny(a.Reason, "\x00\r\n") && (a.RunningOn == "" || a.State == "refused" && lifecycle.ValidID(a.RunningOn))
	ok = ok && len(a.Image) <= 128 && !strings.ContainsAny(a.Image, "\x00\r\n ") && len(a.Version) <= 64 && !strings.ContainsAny(a.Version, "\x00\r\n ") && len(a.Ports) <= 8
	for _, p := range a.Ports {
		ok = ok && lifecycle.ValidID(p.Name) && p.Port != 0 && (p.Protocol == "tcp" || p.Protocol == "udp")
	}
	if a.Address != "" {
		addr, err := netip.ParseAddr(a.Address)
		ok = ok && err == nil && addr.String() == a.Address
	}
	return ok
}

type Disk struct {
	// Source selects one approved path; ID identifies the filesystem. Readers
	// filter approved sources before combining shared-filesystem measurements.
	Source, ID, Mount, Device, Filesystem    string
	RootID                                   string `json:",omitempty"`
	RootGeneration, RootRevision             uint64 `json:",omitempty"`
	Total, Used, Free, Available, InodesFree uint64
}

type Usage struct {
	Tenant               string
	Containers, Problems uint64
	CPUUsed, MemoryUsed  *uint64 `json:",omitempty"`
	Complete             bool    // every selected native was inspected; partial is not zero
}

// Task is diagnostic evidence of an exact original native. It never replaces
// the lifecycle's approved Start/Exit witness or authorizes another Start.
type Task struct {
	Tenant, App, Deployment, Key, Native string
	Generation, Revision                 uint64
	Fact                                 containerops.TaskFact
	StartedAt                            string `json:",omitempty"`
	ExitCode                             *int64 `json:",omitempty"`
}

// RegistryPull is the last actual pull outcome for one tenant/authority on a
// node. CompletedAt is the original completion time; envelope At may be a later
// replication sample. Sequence orders completions even in the same millisecond.
type RegistryPull struct {
	Tenant, Authority, Source, Stage, Code string
	CompletedAt, Sequence                  uint64
}

func (p RegistryPull) Valid(at uint64) bool {
	return lifecycle.ValidID(p.Tenant) && lifecycle.ValidID(p.Source) && p.Sequence > 0 && p.CompletedAt > 0 && p.CompletedAt <= at && registryAuthority(p.Authority) && (registryclient.PullOutcome{Stage: p.Stage, Code: p.Code}).Valid()
}
func registryAuthority(raw string) bool {
	_, authority, _, err := registryclient.Normalize(raw + "/sfc-observation:check")
	return err == nil && authority == raw
}

// DNSUpstream says a node's upstream DNS status for one tenant (Tenant ""
// for the cluster apps) changed: a reader reads the node's status and
// failures again (userauth dns-upstream-status, dns-upstream-failures). It
// carries no status itself. Sequence orders the changes of one node;
// ChangedAt is when the last one happened.
type DNSUpstream struct {
	Tenant              string `json:",omitempty"`
	Sequence, ChangedAt uint64
}

func (d DNSUpstream) valid(at uint64) bool {
	return (d.Tenant == "" || lifecycle.ValidID(d.Tenant)) && d.Sequence > 0 && d.ChangedAt > 0 && d.ChangedAt <= at
}

// VolumeUsage is the owner's last bounded scan of one converged volume
// (volumes.Usage without host facts). Binding is the volume's native
// binding digest (control.VolumeNativeDigest), so a reader matches the exact
// registered materialization. ScannedAt is the scan time; envelope At may be
// a later republish of the same sample. It never grants a read or a quota.
type VolumeUsage struct {
	Key                          string
	Binding                      [32]byte
	Entries, Files, Directories  uint64
	LogicalBytes, AllocatedBytes uint64
	ScannedAt                    uint64
}

// VolumeUsageMaxAge: a scan older than this is not shown (Unix ms).
const VolumeUsageMaxAge = uint64(30 * 60_000)

func (v VolumeUsage) valid(at uint64) bool {
	return v.Key != "" && len(v.Key) <= 512 && !strings.ContainsAny(v.Key, "\x00\r\n") && v.Binding != ([32]byte{}) && v.Entries > 0 && v.Entries <= 1_000_000 && v.Directories > 0 && v.Files <= v.Entries && v.Directories <= v.Entries-v.Files && v.AllocatedBytes%512 == 0 && v.ScannedAt > 0 && v.ScannedAt <= at
}

type Outage struct{ StartedAt, EndedAt uint64 }

type Link struct {
	Outages                       []Outage `json:",omitempty"`
	ID, Peer, State               string
	RTTMillis, LossPct            *float64 `json:",omitempty"`
	Measurement                   string
	LastHandshakeAt, LastChangeAt uint64
	Samples                       uint64
	// Dialer is the node that opened the SFCP session now carrying the
	// pair's traffic (this node or Peer); empty while the link is down.
	Dialer string `json:",omitempty"`
	// Via is the member whose transit session carries the pair's traffic;
	// empty when the link is direct (devel/design/sfcp-transit.md).
	Via string `json:",omitempty"`
	// Transit is why this node cannot open a transit session to the peer
	// now (a fixed text such as "the outer DATAGRAM limit is under 1244
	// bytes: the inner QUIC cannot start"); empty when it works or was not
	// tried.
	Transit string `json:",omitempty"`
}

type Consensus struct {
	LogKnown, LogBytesKnown, SnapshotKnown            bool
	Role, Leader                                      string
	Term, LastIndex, CommitIndex, AppliedIndex        uint64
	SnapshotIndex, SnapshotBytes, SnapshotAt          uint64
	LogFirstIndex, LogLastIndex, LogEntries, LogBytes uint64
	SnapshotIntervalMillis, TrailingLogs              uint64
}

type Report struct {
	Kind         string
	Schema       uint8
	Cluster      [32]byte
	Node         string
	Key          [32]byte
	Index, At    uint64
	Host         *Host         `json:",omitempty"`
	Disk         *Disk         `json:",omitempty"`
	Usage        *Usage        `json:",omitempty"`
	Link         *Link         `json:",omitempty"`
	Consensus    *Consensus    `json:",omitempty"`
	Task         *Task         `json:",omitempty"`
	RegistryPull *RegistryPull `json:",omitempty"`
	DNSUpstream  *DNSUpstream  `json:",omitempty"`
	Volume       *VolumeUsage  `json:",omitempty"`
	Devices      *Devices      `json:",omitempty"`
	// Signature stays the last field: the signed bytes of a report with
	// fields this build does not know are found by cutting it off.
	Signature []byte
	// signed is set by Decode for a report that is not the form this build
	// writes (a newer build's, with more fields): the bytes its signature
	// covers. Such a report is passed on as received, never rewritten.
	signed []byte
}

func SigningBytes(r Report) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-node-observation-1\x00"), raw...)
}

// signedBytes is what the signature of the received report raw covers: raw
// with the value of its last field, Signature, null.
func signedBytes(raw []byte) ([]byte, bool) {
	const mark = `,"Signature":"`
	i := bytes.LastIndex(raw, []byte(mark))
	if i < 0 || !bytes.HasSuffix(raw, []byte(`"}`)) || bytes.IndexByte(raw[i+len(mark):len(raw)-2], '"') >= 0 {
		return nil, false
	}
	out := append([]byte("sfc-node-observation-1\x00"), raw[:i]...)
	return append(out, `,"Signature":null}`...), true
}

func (r Report) Valid() bool {
	if r.Kind != "node-observation" || r.Schema != 1 || r.Cluster == ([32]byte{}) || !lifecycle.ValidID(r.Node) || r.Key == ([32]byte{}) || r.At == 0 || r.Index == 0 {
		return false
	}
	count := 0
	if d := r.Devices; d != nil {
		count++
		if !d.valid() {
			return false
		}
	}
	if v := r.Volume; v != nil {
		count++
		if !v.valid(r.At) {
			return false
		}
	}
	if d := r.DNSUpstream; d != nil {
		count++
		if !d.valid(r.At) {
			return false
		}
	}
	if p := r.RegistryPull; p != nil {
		count++
		if !p.Valid(r.At) {
			return false
		}
	}
	if task := r.Task; task != nil {
		count++
		if !lifecycle.ValidID(task.Tenant) || !lifecycle.ValidID(task.App) || !lifecycle.ValidID(task.Deployment) || !strings.HasPrefix(task.Key, "workload/task/"+task.Tenant+"/"+task.App+"/") || len(task.Key) > 512 || strings.ContainsAny(task.Key+task.Native+task.StartedAt, "\x00\r\n") || task.Generation == 0 || task.Revision < task.Generation || task.Native == "" || len(task.Native) > 256 || len(task.StartedAt) > 64 || !task.Fact.Valid(r.At/1000) || task.ExitCode != nil && task.Fact.State != "exited" {
			return false
		}
	}
	if h := r.Host; h != nil {
		count++
		if !validFeatureNames(h.Features) {
			return false
		}
		if len(h.ClusterApps) > 16 {
			return false
		}
		for i, a := range h.ClusterApps {
			if !a.valid() || i > 0 && a.Name <= h.ClusterApps[i-1].Name {
				return false
			}
		}
		if len(h.TunnelWaits) > 32 || h.Build != nil && !h.Build.valid() || h.Unready != nil && (h.ModuleReady || !h.Unready.valid()) {
			return false
		}
		if !validVolumeWaits(h.VolumeWaits) || len(h.ForwardBlocks) > 16 || !validRootTenants(h.RootTenants) || len(h.Fetches) > MaxImageFetches || len(h.Pulls) > MaxImagePulls || !validTransitLine(h.Transit) {
			return false
		}
		if w := h.WebDaemon; w != nil && (len(w.Version) > 64 || w.Up && w.Seen != 0) {
			return false
		}
		if p := h.Pause; p != nil && (p.Revision == 0 || p.Stopped < 0 || p.Stopped > p.Total) {
			return false
		}
		if h.StartTries != nil && !h.StartTries.valid() {
			return false
		}
		for _, f := range h.Fetches {
			if !f.valid() {
				return false
			}
		}
		for _, p := range h.Pulls {
			if !p.valid() {
				return false
			}
		}
		for _, b := range h.ForwardBlocks {
			if !b.valid() {
				return false
			}
		}
		for _, w := range h.TunnelWaits {
			if !lifecycle.ValidID(w.Tenant) || !lifecycle.ValidID(w.Network) || w.Reason == "" || len(w.Reason) > 256 || strings.ContainsAny(w.Reason, "\x00\r\n") {
				return false
			}
		}
		if h.Version == "" || len(h.Version) > 64 || strings.ContainsAny(h.Version, "\x00\r\n") || h.CPUUsed != nil && *h.CPUUsed > h.CPUCapacity || h.CPUSteal != nil && (*h.CPUSteal > h.CPUCapacity || h.CPUUsed != nil && *h.CPUUsed > h.CPUCapacity-*h.CPUSteal) || (h.MemoryTotal == nil) != (h.MemoryUsed == nil) || h.MemoryTotal != nil && (*h.MemoryTotal == 0 || *h.MemoryUsed > *h.MemoryTotal) {
			return false
		}
	}
	if d := r.Disk; d != nil {
		count++
		if strings.HasPrefix(d.Source, "root/") != (d.RootID != "") {
			return false
		}
		if d.Source != "system" && d.Source != "container-runtime" && d.Source != "root/"+d.RootID || d.RootID != "" && (!lifecycle.ValidID(d.RootID) || d.RootGeneration == 0 || d.RootRevision < d.RootGeneration) || d.RootID == "" && (d.RootGeneration != 0 || d.RootRevision != 0) || len(d.ID) != 64 || d.Mount == "" || len(d.Mount) > 4096 || len(d.Device) > 4096 || len(d.Filesystem) > 64 || d.Total == 0 || d.Free > d.Total || d.Used != d.Total-d.Free || d.Available > d.Free || strings.ContainsAny(d.ID+d.Mount+d.Device+d.Filesystem, "\x00\r\n") {
			return false
		}
		if raw, err := hex.DecodeString(d.ID); err != nil || hex.EncodeToString(raw) != d.ID {
			return false
		}
	}
	if u := r.Usage; u != nil {
		count++
		if !lifecycle.ValidID(u.Tenant) || u.Problems > u.Containers || !u.Complete && (u.CPUUsed != nil || u.MemoryUsed != nil) {
			return false
		}
	}
	if l := r.Link; l != nil {
		count++
		if !lifecycle.ValidID(l.Peer) || l.Peer == r.Node || l.ID != PairID(r.Node, l.Peer) || l.State != "up" && l.State != "degraded" && l.State != "down" || l.LastHandshakeAt > r.At || l.LastChangeAt > r.At || l.LastChangeAt == 0 || l.Measurement == "" || len(l.Measurement) > 64 || l.Dialer != "" && l.Dialer != r.Node && l.Dialer != l.Peer || l.Via != "" && (!lifecycle.ValidID(l.Via) || l.Via == r.Node || l.Via == l.Peer || l.Dialer == "") {
			return false
		}
		for _, n := range []*float64{l.RTTMillis, l.LossPct} {
			if n != nil && (math.IsInf(*n, 0) || math.IsNaN(*n) || *n < 0) {
				return false
			}
		}
		if len(l.Outages) > 8 {
			return false
		}
		for _, o := range l.Outages {
			if o.StartedAt == 0 || o.StartedAt > r.At || o.EndedAt != 0 && (o.EndedAt < o.StartedAt || o.EndedAt > r.At) {
				return false
			}
		}
		if l.LossPct != nil && *l.LossPct > 100 {
			return false
		}
	}
	if c := r.Consensus; c != nil {
		count++
		if c.Role != "leader" && c.Role != "follower" && c.Role != "candidate" && c.Role != "non-voter" || c.Leader != "" && !lifecycle.ValidID(c.Leader) || c.CommitIndex > c.LastIndex || c.AppliedIndex > c.CommitIndex || c.SnapshotAt > r.At || c.LogFirstIndex > c.LogLastIndex && c.LogLastIndex != 0 {
			return false
		}
	}
	raw, err := json.Marshal(r)
	if count != 1 || err != nil || len(raw) > MaxReportBytes {
		return false
	}
	message := r.signed
	if message != nil {
		raw = append(append(raw, 0), message...)
	}
	sum := sha256.Sum256(raw)
	if signatures.has(sum) {
		return true
	}
	if message == nil {
		message = SigningBytes(r)
	}
	if !ed25519.Verify(ed25519.PublicKey(r.Key[:]), message, r.Signature) {
		return false
	}
	signatures.add(sum)
	return true
}

// Decode reads a report received from a server or read back from the store.
// Fields this build does not know are ignored, so a newer server's report is
// still read; size, signature and content checks are the same for both.
func Decode(raw []byte) (Report, error) {
	if len(raw) > MaxReportBytes {
		return Report{}, ErrReport
	}
	r, err := schema.DecodeLenient[Report](raw)
	if err != nil {
		return Report{}, ErrReport
	}
	if canonical, err := json.Marshal(r); err != nil || !bytes.Equal(canonical, raw) {
		signed, ok := signedBytes(raw)
		if !ok {
			return Report{}, ErrReport
		}
		r.signed = signed
	}
	if !r.Valid() {
		return Report{}, ErrReport
	}
	return r, nil
}

func (r Report) Source() string {
	switch {
	case r.RegistryPull != nil:
		digest := sha256.Sum256([]byte(r.RegistryPull.Authority))
		return "registry-pull/" + r.RegistryPull.Tenant + "/" + hex.EncodeToString(digest[:])
	case r.DNSUpstream != nil:
		if r.DNSUpstream.Tenant == "" {
			return "dns-upstream"
		}
		return "dns-upstream/" + r.DNSUpstream.Tenant
	case r.Task != nil:
		return "task/" + r.Task.Key
	case r.Volume != nil:
		return "volume/" + r.Volume.Key
	case r.Host != nil:
		return "host"
	case r.Devices != nil:
		return "devices"
	case r.Disk != nil:
		return "disk/" + r.Disk.Source
	case r.Usage != nil:
		return "usage/" + r.Usage.Tenant
	case r.Link != nil:
		return "link/" + r.Link.Peer
	case r.Consensus != nil:
		return "consensus"
	}
	return ""
}

func PairID(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "/" + b
}

func FilesystemID(node, filesystem string) string {
	digest := sha256.Sum256([]byte("sfc-filesystem-1\x00" + node + "\x00" + filesystem))
	return hex.EncodeToString(digest[:])
}

func Fresh(at, now uint64) bool { return FreshWithin(at, now, access.ClockSkew()) }

// FreshWithin is Fresh with an explicit clock skew window in seconds, for
// the FSM (control.Policy.ClockSkew).
func FreshWithin(at, now uint64, skew int64) bool {
	return at != 0 && skew >= 0 && access.FreshMillisWithin(at, now, MaxAge, uint64(skew))
}

// validFeatureNames: at most buildinfo.MaxFeatures distinct lowercase written names
// (group-set-vN[-postfix], buildinfo), each 1-64 bytes of a-z, 0-9 and '-'.
// Names a newer build defines are accepted as long as they are well formed;
// order is the reporter's, not checked.
func validFeatureNames(names []string) bool {
	if len(names) > buildinfo.MaxFeatures {
		return false
	}
	seen := map[string]bool{}
	for _, n := range names {
		if n == "" || len(n) > 64 || seen[n] {
			return false
		}
		for _, c := range n {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
		seen[n] = true
	}
	return true
}

// ImageFetch is a server's answer for one app wave. Images names the set of
// images the answer is for (deployment.ImagesDigest); Image and Code name the
// first image that could not be pulled or checked.
type ImageFetch struct {
	Tenant, App, Operation string
	Wave                   int
	Images                 string
	State                  string
	Image                  string `json:",omitempty"`
	Code                   string `json:",omitempty"`
	// Progress is how far the pull is while State is fetching (member
	// feature image-progress). It is no answer: nothing waits on it.
	Progress PullProgress `json:",omitzero"`
}

// PullProgress is where one image pull stands.
type PullProgress struct {
	// Bytes of Total are downloaded; until TotalKnown the total still grows.
	Bytes, Total uint64 `json:",omitempty"`
	TotalKnown   bool   `json:",omitempty"`
	Done, Layers uint32 `json:",omitempty"`
	Unpacking    bool   `json:",omitempty"`
	// At is when the pull last moved, in Unix milliseconds.
	At uint64 `json:",omitempty"`
}

// ImagePull is an image a server gets while it makes one container.
type ImagePull struct {
	Key, Image string
	Progress   PullProgress
}

// MaxImagePulls bounds Host.Pulls.
const MaxImagePulls = 32

func (p ImagePull) valid() bool {
	for _, v := range []string{p.Key, p.Image} {
		if v == "" || len(v) > 512 || strings.ContainsFunc(v, unicode.IsControl) {
			return false
		}
	}
	return true
}

// The states of an ImageFetch. Ready and Unchecked let the wave start:
// Unchecked says this server cannot tell before the old containers stop.
const (
	FetchPulling   = "fetching"
	FetchReady     = "ready"
	FetchUnchecked = "unchecked"
	FetchError     = "error"

	MaxImageFetches = 32
	// MaxImageFetchAge is how long an answer counts: two idle rounds.
	MaxImageFetchAge = uint64(10 * 60_000)
)

func (f ImageFetch) valid() bool {
	for _, v := range []string{f.Tenant, f.App, f.Operation} {
		if v == "" || len(v) > 128 || strings.ContainsFunc(v, unicode.IsControl) {
			return false
		}
	}
	switch f.State {
	case FetchPulling, FetchReady, FetchUnchecked, FetchError:
	default:
		return false
	}
	return f.Wave > 0 && f.Wave <= 1024 && len(f.Images) == 16 && len(f.Image) <= 512 && !strings.ContainsFunc(f.Image, unicode.IsControl) && (f.Code == "" || validCode(f.Code))
}

// validTransitLine accepts the fixed lines and any other short printable
// line: a newer node may send a line this build does not know, and the
// whole report must not be dropped for it.
func validTransitLine(s string) bool {
	if len(s) > 64 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
