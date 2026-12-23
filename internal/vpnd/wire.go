// SPDX-License-Identifier: Apache-2.0

// Package vpnd is the contract between sfcd and sfvd, the VPN daemon that
// owns the udp seats of virtual apps (next-version/sfvd-state-model.md).
// sfvd only asks and sfcd never pushes: every request below is sent by sfvd
// on its own connection, one request and one answer per connection, and the
// long ones (Seats, Keys) wait on the sfcd side until their version moves.
// The contract version only grows by adding fields; a peer of another version
// is refused with a reason that names both.
package vpnd

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Version is the contract version both sides send in the request.
const Version = 1

// Operations of a request.
const (
	OpSeats  = "seats"
	OpAllow  = "allowed"
	OpKeys   = "keys"
	OpOccupy = "occupy"
	// The server key (next-version/sfvd-key-rotation.md): only sfvd holds it
	// and Raft keeps nothing of it. sfvd asks whether a command is waiting for
	// it, and reports what it holds (its public key, version and protocols).
	OpCommand = "command"
	OpReport  = "report"
	// OpPackets turns the connection into the packet stream of the udp seat on
	// Port: after the answer, both sides send frames of a 16-bit length and an
	// IP packet (internal/vpnd/packets) until one closes. sfvd has no kernel
	// TUN; wireguard-go reads and writes these packets.
	OpPackets = "packets"
)

// Reason codes of a refused Allowed answer. They are logged on the sfvd side
// and never sent to the client of the tunnel.
const (
	ReasonRevoked      = "key-revoked"
	ReasonNotAllowed   = "user-not-allowed"
	ReasonNoAddress    = "no-reserved-address"
	ReasonNoApp        = "no-such-app"
	ReasonNoAnchor     = "no-anchor"
	ReasonKeyUnknown   = "key-unknown"
	ReasonSourceDenied = "source-not-allowed"
)

// Request is what sfvd sends. Which fields count depends on Op.
type Request struct {
	Version int    `json:"version"`
	Op      string `json:"op"`
	After   uint64 `json:"after,omitempty"`
	Tenant  string `json:"tenant,omitempty"`
	App     string `json:"app,omitempty"`
	Key     string `json:"key,omitempty"`    // client public key (base64)
	Source  string `json:"source,omitempty"` // client endpoint
	Address string `json:"address,omitempty"`
	Up      bool   `json:"up,omitempty"`
	// At is when the handshake of an Occupy up was seen, unix nanoseconds on
	// this node's clock (0: now). Reported only for a handshake that is not a
	// normal rekey, so a user that stays put causes no more reports.
	At int64 `json:"at,omitempty"`
	// Request is the command a report answers ("" for a report sfvd makes on
	// its own: at start and after any change it did itself). KeyID names the
	// key and Key is its public half (base64); both are empty when sfvd holds
	// no key. Failed says why a command was not done. SFVD is sfvd's own
	// version and Protocols the VPN protocols it can serve.
	Request   string   `json:"request,omitempty"`
	KeyID     string   `json:"keyid,omitempty"`
	Failed    string   `json:"failed,omitempty"`
	SFVD      string   `json:"sfvd,omitempty"`
	Protocols []string `json:"protocols,omitempty"`
	// Port names the seat of a packets request (a node has one seat per port).
	Port uint16 `json:"port,omitempty"`
}

// Response is what sfcd answers. Error carries a refusal of the whole request
// (unknown version or op); a refused key is an Allowed answer, not an error.
type Response struct {
	Error   string         `json:"error,omitempty"`
	Seats   *SeatsAnswer   `json:"seats,omitempty"`
	Allowed *AllowedAnswer `json:"allowed,omitempty"`
	Keys    *KeysAnswer    `json:"keys,omitempty"`
	Command *CommandAnswer `json:"command,omitempty"`
}

// Seat is a udp seat this node serves for a virtual app. Anchor is the node
// that injects the app's traffic now (live); empty means there is none.
type Seat struct {
	ID      string   `json:"id"`
	Tenant  string   `json:"tenant"`
	App     string   `json:"app"`
	Port    uint16   `json:"port"`
	Sources []string `json:"sources,omitempty"`
	Anchor  string   `json:"anchor,omitempty"`
}

// SeatsAnswer is the list of seats and its version.
type SeatsAnswer struct {
	Version uint64 `json:"version"`
	Seats   []Seat `json:"seats"`
}

// AllowedAnswer says whether a client key may enter. KeysVersion is the
// version of the app's key set the answer was computed under: an answer is
// never kept past it.
type AllowedAnswer struct {
	Allowed     bool      `json:"allowed"`
	Reason      string    `json:"reason,omitempty"`
	User        string    `json:"user,omitempty"`
	Address     string    `json:"address,omitempty"`
	Expires     time.Time `json:"expires,omitempty"`
	KeysVersion uint64    `json:"keysVersion"`
}

// KeysAnswer is the set of client keys allowed on an app and its version.
type KeysAnswer struct {
	Version uint64   `json:"version"`
	Keys    []string `json:"keys"`
}

// Commands of the server key. Create makes a key when sfvd has none, Recreate
// makes a new one (the old one stops working at once and clients need new
// settings), Destroy removes it and sfvd serves nothing until Create.
const (
	CmdCreate   = "create"
	CmdRecreate = "recreate"
	CmdDestroy  = "destroy"
)

// Protocols sfvd can serve in this build. 0.2.0 serves WireGuard only; a
// protocol is added here when its adapter is.
var Protocols = []string{"wireguard"}

// CommandAnswer is the command of this node, if there is one. Seq moves when a
// command is made or ends, so a long wait on it (After) returns at a new
// command. Request and Command are "" when none is open.
type CommandAnswer struct {
	Seq     uint64 `json:"seq"`
	Request string `json:"request,omitempty"`
	Command string `json:"command,omitempty"`
	// Report is true while this run of sfcd has no report of sfvd (sfcd
	// restarted, or sfvd came first): sfvd reports what it holds, with no
	// command, and the flag goes down.
	Report bool `json:"report,omitempty"`
}

// KeyIDOf names an operating public key: the first 8 bytes of its SHA-256, in
// lowercase hex. sfvd and sfcd both name a key this way; the cluster book
// stores the name next to the key.
func KeyIDOf(public [32]byte) string {
	h := sha256.Sum256(public[:])
	return hex.EncodeToString(h[:8])
}
