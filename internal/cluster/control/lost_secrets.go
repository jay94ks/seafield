// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The secrets a force removal accepted losing are marked in the members
// directory, in the removal's own entry (membership/lost.go). A reader that
// failed to open an item asks LostSecret; a mark stops counting as soon as the
// item has another digest, and the next members entry drops it.

// LostName names one lost item for an administrator: kind and id, never a
// value. A LostName with an empty ID stands for every item of its kind that
// was lost (Count of them), once the list passed membership.MaxLostSecrets.
type LostName struct {
	Kind  string
	ID    string `json:",omitempty"`
	Count int    `json:",omitempty"`
	// Names are the domain names of a lost certificate key (they are public):
	// what a renewal needs to find the certificate to issue again.
	Names []string `json:",omitempty"`
}

// LostSecret reports whether the item (kind in the words of a holder receipt)
// was accepted as lost with this digest. Readers call it only after opening the
// item failed: a holder that comes back with a backup must still open it.
func (p Policy) LostSecret(s state.State, kind, id string, digest [32]byte) bool {
	d, err := p.Members(s)
	return err == nil && d.IsLost(kind, id, digest)
}

// LostSecrets lists the secrets marked lost, by kind and id.
func (p Policy) LostSecrets(s state.State) ([]LostName, error) {
	d, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	return p.lostNames(s, d), nil
}

// lostNames lists the marks; a lost certificate key carries its record's domain
// names.
func (p Policy) lostNames(s state.State, d membership.Directory) []LostName {
	var out []LostName
	var names map[string][]string
	for _, l := range d.Lost {
		n := LostName{Kind: l.Kind, ID: l.ID}
		if l.Kind == HolderCertKey {
			if names == nil {
				names = map[string][]string{}
				if book, err := p.CertRecords(s); err == nil {
					for _, rec := range book.Records {
						names[rec.ID.String()] = rec.Names
					}
				}
			}
			n.Names = slices.Clone(names[l.ID])
		}
		out = append(out, n)
	}
	for _, k := range d.LostKinds {
		out = append(out, LostName{Kind: k.Kind, Count: k.Count})
	}
	return out
}

type lostKey struct{ kind, id string }

// currentSecrets is every item a holder receipt can name, with the digest the
// committed state gives it now.
func (p Policy) currentSecrets(s state.State) (map[lostKey][32]byte, error) {
	out := map[lostKey][32]byte{}
	v, err := p.Vault(s)
	if err != nil {
		return nil, err
	}
	for realm, tree := range v.Trees {
		for _, h := range tree.BuiltinHoldings() {
			out[lostKey{HolderVault, VaultHolderID(realm, h.Kind, h.Object, h.Revision)}] = h.Digest
		}
	}
	for key, o := range s.Objects(CredentialsKey + "/") {
		if !o.Present {
			continue
		}
		id := strings.TrimPrefix(key, CredentialsKey+"/")
		r, found, err := p.BuiltinCredential(s, id)
		if err != nil {
			return nil, err
		}
		if found {
			out[lostKey{HolderCredential, id}] = r.Digest
		}
	}
	accounts, err := p.ProviderAccounts(s)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts.Accounts {
		out[lostKey{HolderProvider, hex.EncodeToString(a.Credential.KeyID[:])}] = a.Credential.Digest
	}
	book, err := p.CertRecords(s)
	if err != nil {
		return nil, err
	}
	for _, rec := range book.Records {
		out[lostKey{HolderCertKey, rec.ID.String()}] = certKeyNeedDigest(rec.ID)
	}
	return out, nil
}

// keepLost drops the marks that no longer stand. It runs on the entry that
// writes the directory and never advances the revision itself; a state that
// cannot be read keeps every mark.
func (p Policy) keepLost(s state.State, d membership.Directory) membership.Directory {
	if len(d.Lost) == 0 && len(d.LostKinds) == 0 {
		return d
	}
	now, err := p.currentSecrets(s)
	if err != nil {
		return d
	}
	kinds := map[string]bool{}
	for k := range now {
		kinds[k.kind] = true
	}
	return d.KeepLost(func(kind, id string, digest [32]byte) bool {
		cur, ok := now[lostKey{kind, id}]
		return ok && cur == digest
	}, func(kind string) bool { return kinds[kind] })
}
