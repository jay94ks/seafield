// SPDX-License-Identifier: Apache-2.0

// Package vpnd is the contract between sfcd and sfvd, the VPN daemon that
// owns the udp seats of virtual apps (next-version/sfvd-state-model.md).
// sfvd only asks and sfcd never pushes: every request below is sent by sfvd
// on its own connection, one request and one answer per connection, and the
// long ones (Seats, Keys) wait on the sfcd side until their version moves.
// The contract version only grows by adding fields; a peer of another version
// is refused with a reason that names both.
package vpnd

import "time"

// Version is the contract version both sides send in the request.
const Version = 1

// Operations of a request.
const (
	OpSeats  = "seats"
	OpAllow  = "allowed"
	OpKeys   = "keys"
	OpOccupy = "occupy"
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
}

// Response is what sfcd answers. Error carries a refusal of the whole request
// (unknown version or op); a refused key is an Allowed answer, not an error.
type Response struct {
	Error   string         `json:"error,omitempty"`
	Seats   *SeatsAnswer   `json:"seats,omitempty"`
	Allowed *AllowedAnswer `json:"allowed,omitempty"`
	Keys    *KeysAnswer    `json:"keys,omitempty"`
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
