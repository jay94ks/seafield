// SPDX-License-Identifier: Apache-2.0

package api

// The server key of a node's sfvd: what an administrator asks of the node that
// serves a VPN entrance (next-version/sfvd-key-rotation.md). Only sfvd holds
// the key and Raft keeps nothing of it. A command lives in that node's memory
// and ends when sfvd reports its result, so the tool that starts one keeps
// asking until then, and says "not done" for anything else.
const (
	VPNKeyStart  = "start"  // open a command on the node
	VPNKeyStatus = "status" // where a command stands
	VPNKeyCancel = "cancel" // give up a command sfvd has not taken yet
	VPNKeyShow   = "show"   // what sfvd reported (public key, version, protocols)
)

// Commands of start.
const (
	VPNKeyCreate   = "create"   // make a key when there is none
	VPNKeyRecreate = "recreate" // make a new key: clients need new settings
	VPNKeyDestroy  = "destroy"  // remove the key: the node serves nothing
)

// VPNKeyQuery is one question about the server key of the node Node.
type VPNKeyQuery struct {
	Node    string
	Op      string
	Command string `json:",omitempty"` // start: one of the commands above
	Request string `json:",omitempty"` // status and cancel: the id start returned
}

// VPNKeyReply is where a command stands, or what sfvd reported. State of a
// command is one of open (asked for; sfvd has not reported), done (sfvd
// reported its result and KeyID is the key in use, none after a destroy),
// failed (sfvd could not do it; Reason says why), cancelled, refused (start
// only: another command of the node is open, or this node has no sfvd that
// asked lately; Reason says so) or unknown (this node never had the command or
// restarted since).
//
// Before is the key id sfvd had reported when a command started. Current,
// PublicKey (base64), SFVD (its version) and Protocols are what sfvd reported
// last; Online says sfvd asked sfcd lately, and without it the rest is stale. Reported says the node holds a report at all.
type VPNKeyReply struct {
	Request   string
	State     string
	Command   string   `json:",omitempty"`
	Before    string   `json:",omitempty"`
	KeyID     string   `json:",omitempty"`
	Current   string   `json:",omitempty"`
	PublicKey string   `json:",omitempty"`
	SFVD      string   `json:",omitempty"`
	Protocols []string `json:",omitempty"`
	Online    bool     `json:",omitempty"`
	// Reported says sfvd has reported to this run of sfcd; without it nothing
	// is known of its key yet (sfcd restarted and sfvd has not answered), which
	// is not the same as holding no key.
	Reported bool   `json:",omitempty"`
	Reason   string `json:",omitempty"`
}

// VPNKeyMethod starts, looks at or cancels a command of a node's sfvd server
// key, or shows what sfvd reported. System administrators only.
var VPNKeyMethod = Method[VPNKeyQuery, VPNKeyReply]{Name: "vpn-key"}
