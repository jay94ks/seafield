// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
)

// Tree is what is stored: the explicit mappable points and the slots. The
// shape between them (where hosts and paths split) is computed from these
// records by Build, the same on every node, so a change writes only the
// records it touched (design: 자동 분할; R17 B2).
type Tree struct {
	Points map[string]Point `json:",omitempty"`
	Slots  map[string]Slot  `json:",omitempty"`
}

// Clone copies the maps (records are values).
func (t Tree) Clone() Tree {
	return Tree{Points: maps.Clone(t.Points), Slots: maps.Clone(t.Slots)}
}

// Point kinds.
const (
	PointHost = "host"
	PointPort = "port"
	PointPath = "path"
	// PointTCP and PointUDP are the L4 seats (Address.L4).
	PointTCP = "tcp"
	PointUDP = "udp"
)

// Adopted is the provenance of a re-registered domain: the export item's
// digest, its old ID (the host) and its old revision.
type Adopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
}

// Valid is the bound the checkpoint holds it to.
func (a Adopted) Valid() bool {
	if len(a.ExportDigest) != 64 || a.OldID == "" || len(a.OldID) > 256 {
		return false
	}
	for _, c := range a.ExportDigest {
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

// Owner kinds.
const (
	OwnerCluster = "cluster"
	OwnerTenant  = "tenant"
	OwnerApp     = "app"
)

// Owner is who may change a mappable and what is under it. An app owner
// is an app or a standalone container (a progressive app, shown as
// standalone/<name>).
type Owner struct {
	Kind   string
	Tenant string `json:",omitempty"`
	App    string `json:",omitempty"`
}

// HostRequest is a Pending host's asker: the user and the signed
// operation time (unix seconds).
type HostRequest struct {
	By string
	At int64
}

// Point is an explicit mappable: a registered domain, a delegation, a pin,
// or any mappable with its own settings. A point never merges away. Kind
// host addresses a host (Address.Ports and Path unused), port a host and
// port group, path a host, port group and path prefix.
type Point struct {
	ID      string
	Kind    string
	Address Address
	Owner   Owner
	// Domain marks a top-level host registered by add-domain.
	Domain bool `json:",omitempty"`
	// Adopted is where a domain came from when it was re-registered from an
	// export of an older cluster (adopt-domain); nil for any other point.
	Adopted *Adopted `json:",omitempty"`
	// Pinned keeps a mappable that would otherwise merge (an on/off point).
	Pinned bool `json:",omitempty"`
	// Reserved refuses custom registration under it (set by sfcd only).
	Reserved bool `json:",omitempty"`
	// Pending is a tenant's request for a host under a cluster domain,
	// waiting for a cluster manager; nothing under it is served.
	Pending bool `json:",omitempty"`
	// Request is who asked for a Pending host and when (the approval
	// queue shows both); it goes when the host is approved.
	Request *HostRequest `json:",omitempty"`
	// Off is the voted state (Enabled false); kept inverted so the zero
	// value is on.
	Off bool `json:",omitempty"`
	// Placement names where the mappable runs (placement-set, cluster
	// managers only); empty runs it on every ingress node. With one, only
	// the named nodes hold its TLS key.
	Placement    []Place        `json:",omitempty"`
	Certificates []CertSelector `json:",omitempty"`
	Aliases      []string       `json:",omitempty"`
	Ports        []Port         `json:",omitempty"`
	Routable     *RoutableRef   `json:",omitempty"`
	Errors       []ErrorRule    `json:",omitempty"`
	// MinimalErrors (a port mappable, minimal-errors-set) answers every
	// 4xx/5xx of the apps under it with the Seafield error page for that
	// status instead of the app's own body; an error rule that matches
	// still wins.
	MinimalErrors bool      `json:",omitempty"`
	Disabled      *Disabled `json:",omitempty"`
	Auto          *Auto     `json:",omitempty"`
	Revision      uint64    `json:",omitempty"`
	// Since is the tree revision a Domain point was added at: its
	// generation, which binds its DNS records (control/dns-records). Only
	// a domain-add of an actor with StampSince writes it (always, 0.1.0
	// baseline); 0 means none was stamped.
	Since uint64          `json:",omitempty"`
	Extra json.RawMessage `json:",omitempty"`
}

// Slot kinds (what a slot holds).
const (
	SlotBalance  = "balance"
	SlotStatic   = "static"
	SlotRedirect = "redirect"
)

// Slot is a leaf: a load-balancing slot with entries, a static reply or a
// redirect. Its match kind (named, pattern, wildcard) follows from the last
// part of its address. An Internal slot has no address of its own: Name
// names it inside its host and only error rules reach it.
type Slot struct {
	ID       string
	Address  Address
	Owner    Owner
	Kind     string
	Internal bool   `json:",omitempty"`
	Name     string `json:",omitempty"`
	// Order ranks pattern slots of one branch (lower first).
	Order    int             `json:",omitempty"`
	Off      bool            `json:",omitempty"`
	Entries  []Entry         `json:",omitempty"`
	Rotation *Rotation       `json:",omitempty"`
	Limits   json.RawMessage `json:",omitempty"`
	// Recheck (seconds) is how long a down backend of this slot's targets
	// waits for its recheck: 0 is the default (180), else 10–300 (Jay
	// 2026-12-01). A target several slots name takes the shortest.
	Recheck  uint16      `json:",omitempty"`
	Static   *Static     `json:",omitempty"`
	Redirect *Redirect   `json:",omitempty"`
	Errors   []ErrorRule `json:",omitempty"`
	Disabled *Disabled   `json:",omitempty"`
	Auto     *Auto       `json:",omitempty"`
	Revision uint64      `json:",omitempty"`
}

// Entry is one target of a load-balancing slot.
type Entry struct {
	ID     string
	Off    bool   `json:",omitempty"`
	Weight uint32 `json:",omitempty"`
	Target Target
	Auto   *Auto `json:",omitempty"`
}

// Target kinds.
const (
	TargetApp        = "app"
	TargetStandalone = "standalone"
	TargetRegistry   = "registry"
	TargetClusterApp = "cluster-app"
)

// Target is what an entry sends to. Balance is the target's own Task
// choice (ingress.Balance, kept raw so this package stays below ingress).
type Target struct {
	Kind    string
	Tenant  string `json:",omitempty"`
	Name    string
	Service string          `json:",omitempty"`
	Port    uint16          `json:",omitempty"`
	Network string          `json:",omitempty"`
	Health  string          `json:",omitempty"`
	Balance json.RawMessage `json:",omitempty"`
}

// Rotation picks an entry: round-robin (default), weighted, least-request,
// hash (Key), random, failover.
type Rotation struct {
	Method string
	Key    string `json:",omitempty"`
}

// Static is a fixed reply (Body at most StaticBodyMax).
type Static struct {
	Status      int
	ContentType string            `json:",omitempty"`
	Headers     map[string]string `json:",omitempty"`
	Body        []byte            `json:",omitempty"`
}

// StaticBodyMax bounds a static body (and the web upload).
const StaticBodyMax = 64 << 10

// Redirect sends the client elsewhere.
type Redirect struct {
	To        string
	Status    int  `json:",omitempty"`
	KeepQuery bool `json:",omitempty"`
}

// ErrorTargetSeafield is the reserved error rule target that answers with
// the Seafield error page for the status (a type branch's Status first).
const ErrorTargetSeafield = "@seafield"

// ErrorRule hands a failed request to another slot (or ErrorTargetSeafield): Match is upstream
// statuses (`403`, `5xx`, `500-504`) or ingress failures (`upstream-dial`,
// `timeout`, `no-target`, `disabled`, `limit`); Types picks by media type
// before To.
type ErrorRule struct {
	Match []string
	To    string     `json:",omitempty"`
	Types []TypeRule `json:",omitempty"`
}

// TypeRule is one media-type branch of an error rule.
type TypeRule struct {
	Media  string
	To     string
	Status int `json:",omitempty"`
}

// Disabled overrides the reply of a stopped path: Hold (temporary stop,
// default 503) and Voted (voted off, default 404). Zero inherits.
type Disabled struct {
	Hold  int `json:",omitempty"`
	Voted int `json:",omitempty"`
}

// Auto marks a record a definition built: By is `app/<name>`,
// `standalone/<name>`, `acme` or `split`.
type Auto struct {
	By       string
	Revision uint64 `json:",omitempty"`
}

// RoutableRef makes a mappable code-driven: Kind as written, Resolved the tag
// the writer resolved latest to (equal to Kind when exact).
type RoutableRef struct {
	Kind     string
	Resolved string          `json:",omitempty"`
	Config   json.RawMessage `json:",omitempty"`
}

// Place is one node or gateway that serves a part of the tree.
type Place struct {
	Node    string `json:",omitempty"`
	Gateway string `json:",omitempty"`
}

// CertSelector picks certificates from the cluster store: by Host (and
// Family), by ID prefix, or by Issuer + Serial.
type CertSelector struct {
	Host   string `json:",omitempty"`
	Family string `json:",omitempty"`
	ID     string `json:",omitempty"`
	Issuer string `json:",omitempty"`
	Serial string `json:",omitempty"`
}

// Port is one listener port of a port group. Upgrade nil follows the
// default: on for a plain port of the default group when the host has a
// certificate (Jay decision 19).
type Port struct {
	Number    uint16
	Secured   bool
	Protocols []string `json:",omitempty"`
	Upgrade   *bool    `json:",omitempty"`
}

// Protocols.
const (
	ProtoHTTP1 = "http/1.1"
	ProtoHTTP2 = "h2"
	ProtoHTTP3 = "h3"
)

// DefaultProtocols are a port's protocols when none are written.
func DefaultProtocols(secured bool) []string {
	if secured {
		return []string{ProtoHTTP1, ProtoHTTP2}
	}
	return []string{ProtoHTTP1}
}

func shortID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return prefix + hex.EncodeToString(h.Sum(nil)[:8])
}

// SlotID is the stable ID of the slot at a (internal slots: host + name).
// Splits and merges never change it; a slot re-created at the same address
// gets the same ID.
func SlotID(a Address, internal bool, name string) string {
	if internal {
		return shortID("s-", "internal", a.Host, name)
	}
	return shortID("s-", a.Endpoint(), a.Path)
}

// PointID is the stable ID of the point of kind at a.
func PointID(kind string, a Address) string {
	switch kind {
	case PointHost:
		return shortID("m-", kind, a.Host)
	case PointPort:
		return shortID("m-", kind, a.Endpoint())
	}
	return shortID("m-", kind, a.Endpoint(), a.Path)
}

// EntryID is the stable ID of an entry for target t.
func EntryID(t Target) string {
	return shortID("e-", t.Kind, t.Tenant, t.Name, t.Service, itoa(int(t.Port)))
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
