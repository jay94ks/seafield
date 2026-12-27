// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// lastLoginRefusal refuses, before anything is proposed, an account turning
// off its own private key when nothing that can log in would be left: compat
// passwords, tokens and federation rules never log in to the cluster. A
// recovery card counts, the account can be recovered with it. It is a guard
// for the user and not a security border, so the reducer's verdict stays as
// it is and a server without this check still takes the request.
func lastLoginRefusal(c access.Catalog, op control.UserOperation) *api.Refusal {
	if op.Change.Action != "disable-credential" {
		return nil
	}
	q, err := schema.Decode[access.CredentialDisable](op.Change.Payload)
	if err != nil || q.User != op.Session.User {
		return nil
	}
	u, ok := c.User(q.User)
	if !ok || !leavesNoLogin(u, q.Credential) {
		return nil
	}
	return &api.Refusal{Code: api.RefuseLastLogin, Reason: "this is the account's last way to log in; add another key first (sfcli user key add)"}
}

// leavesNoLogin: credential is the account's enabled private key and no
// other enabled credential can log in.
func leavesNoLogin(u access.User, credential string) bool {
	turnsOffKey := false
	for _, v := range u.Credentials {
		switch {
		case v.ID == credential:
			turnsOffKey = v.Enabled && v.Method == access.PrivateKey
		case v.Enabled && (v.Method == access.PrivateKey || v.Method == access.Password || v.Method == access.Token || v.Method == access.RecoveryCard):
			return false
		}
	}
	return turnsOffKey
}
