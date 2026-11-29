// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/access"
)

type Ticket struct {
	Schema                                uint8
	Cluster                               [32]byte
	User, Username, Credential            string
	AccountRevision                       uint64
	SessionKey, UserKey, Challenge, Nonce [32]byte
	Issuer                                [32]byte
	IssuedAt, Deadline                    int64
	Signature                             []byte
	AuthMethod                            access.Method `json:",omitempty"`
	VerifierRef                           string        `json:",omitempty"`
}

type UserView struct {
	ID, Username string
	Revision     uint64
	SystemAdmin  bool
}

type TenantView struct {
	ID           string
	Revision     uint64
	Role         access.Role
	AllowedNodes []string
}
