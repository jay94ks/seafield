// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// UserMembership is a tenant membership of the account.
type UserMembership struct {
	Tenant  string
	Role    access.Role
	Enabled bool
}

// UserData is the Data of a "users" item. Revisions, sessions, recovery
// requests and the primary-seen flag are not carried: the new cluster decides
// them.
type UserData struct {
	ID, Username   string
	Enabled        bool
	SystemAdmin    bool
	AutomationOnly bool `json:",omitempty"`
	Operations     []string
	// Credentials are the whole public records, whatever the method: a
	// compat token or federation rule has nothing else to seal, a recovery
	// card keeps its serial. Only verifier material is sealed, apart.
	Credentials []access.Credential
	Memberships []UserMembership `json:",omitempty"`
}

// CredentialData is the Data of a "user-credentials" item: whose verifier the
// sealed box holds. The value is only in the box.
type CredentialData struct {
	UserID, CredentialID string
	Method               access.Method
}

// Users converts the accounts and their memberships. Every credential's
// public record is carried whole; a verifier (password, token, recovery card,
// compat password) goes as a sealed "user-credentials" item. A verifier held
// by an external provider, or one already consumed (consumed says so), refuses
// the export by name: nothing is dropped silently.
func Users(all []access.User, members []access.Membership, consumed func(verifierRef string) (bool, error)) (users, creds []exportbundle.Record, err error) {
	byUser := map[string][]UserMembership{}
	for _, m := range members {
		byUser[m.User] = append(byUser[m.User], UserMembership{Tenant: m.Tenant, Role: m.Role, Enabled: m.Enabled})
	}
	for _, u := range all {
		d := UserData{ID: u.ID, Username: u.Username, Enabled: u.Enabled, SystemAdmin: u.SystemAdmin, AutomationOnly: u.AutomationOnly, Operations: slices.Clone(u.Operations), Memberships: byUser[u.ID]}
		for _, c := range u.Credentials {
			if c.VerifierRef != "" {
				if !strings.HasPrefix(c.VerifierRef, "vault/builtin/") {
					return nil, nil, fmt.Errorf("exportsource: account %s credential %s keeps its verifier in an external provider, which cannot be exported", u.ID, c.ID)
				}
				if used, err := consumed(c.VerifierRef); err != nil {
					return nil, nil, err
				} else if used {
					return nil, nil, fmt.Errorf("exportsource: account %s credential %s is a single-use credential that is already used: remove it before the export", u.ID, c.ID)
				}
				raw, err := json.Marshal(CredentialData{UserID: u.ID, CredentialID: c.ID, Method: c.Method})
				if err != nil {
					return nil, nil, err
				}
				creds = append(creds, exportbundle.Record{OldID: c.VerifierRef, OldRevision: 1, Data: raw, HasSecret: true})
			} else if c.Method == access.Password || c.Method == access.Token || c.Method == access.RecoveryCard || c.Method == access.CompatPassword {
				return nil, nil, fmt.Errorf("exportsource: account %s credential %s has no verifier reference", u.ID, c.ID)
			}
			c.Revision = 0 // the new cluster counts its own
			c.Operations, c.VolumeFiles = slices.Clone(c.Operations), slices.Clone(c.VolumeFiles)
			d.Credentials = append(d.Credentials, c)
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, nil, err
		}
		users = append(users, exportbundle.Record{OldID: u.ID, OldRevision: max(u.Revision, 1), Data: raw})
	}
	sort.Slice(users, func(i, j int) bool { return users[i].OldID < users[j].OldID })
	sort.Slice(creds, func(i, j int) bool { return creds[i].OldID < creds[j].OldID })
	return users, creds, nil
}
