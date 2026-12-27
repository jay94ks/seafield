// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network/services"
)

// AdoptNetworkDNSAction registers the DNS policy of one managed network from an
// export of an older cluster. Its payload is exportbundle.Adoption.
const AdoptNetworkDNSAction = "adopt-network-dns"

// NetworkDNSAdoption is the Data of a "network-dns" item: the definition the
// new cluster's configure-network-dns takes, without cluster, principal or
// readiness (the new cluster makes those).
type NetworkDNSAdoption struct {
	Tenant, Network string
	Policy          services.ManagedDNSPolicy
}

// adoptNetworkDNS is the adopt-network-dns reduction on the resources book. It
// runs the configure-network-dns reduction on the definition, so the same
// rules apply (the network exists, a policy that serves needs its member
// nodes), and it never takes over a policy somebody set here (ADOPT_EXISTS).
// The same digest again is ADOPT_ALREADY; another digest replaces the recorded
// one only under adoptSettingCheck, and an empty Data disables the policy the
// adoption made (a policy is never deleted, only disabled).
func (p Policy) adoptNetworkDNS(s state.State, c access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "network-dns")
	if code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	var d NetworkDNSAdoption
	key := ""
	if len(a.Data) != 0 {
		if !strictAdoptData(a.Data, &d) || d.Policy.Upstreams == nil {
			return refuse(AdoptDigestMismatch, "adopt network-dns: the item's data is not the DNS policy "+a.OldID)
		}
		key = services.ManagedDNSKey(d.Tenant, d.Network)
	} else if t, n, ok := splitNetworkID(a.OldID); ok {
		d.Tenant, d.Network = t, n
		key = services.ManagedDNSKey(t, n)
	}
	if key == "" || a.OldID != d.Tenant+"/"+d.Network {
		return refuse(AdoptDigestMismatch, "adopt network-dns: the item's data is not the DNS policy "+a.OldID)
	}
	if t, ok := c.Tenant(d.Tenant); !ok || t.Phase == access.TenantDeleted {
		return refuse(AdoptCheckRefused, "adopt network-dns: the tenant "+d.Tenant+" of "+a.OldID+" is not adopted yet")
	}
	sources, err := p.ManagedDNS(s)
	if err != nil {
		return nil, state.Invalid
	}
	object := s.Object(key)
	old, exists := sources[key]
	var rec *adoptedSetting
	unchanged := false
	if exists && old.Adopted != nil {
		written, _ := json.Marshal(old.Definition)
		unchanged = sha256.Sum256(written) == old.Adopted.Written
		if !old.Adopted.TakenBack {
			rec = &adoptedSetting{ExportDigest: old.Adopted.ExportDigest, OldRevision: old.Adopted.OldRevision, Changed: !unchanged}
		}
	}
	// A policy the adoption made and a later import took back is free for
	// the next item unless somebody changed it since.
	freed := exists && old.Adopted != nil && old.Adopted.TakenBack && unchanged
	if exists && old.Adopted != nil && old.Adopted.TakenBack && !unchanged {
		return refuse(AdoptCheckRefused, "adopt network-dns: the DNS policy "+a.OldID+" was changed in this cluster since it was adopted")
	}
	if exists && old.Adopted == nil && (a.Replaces != "" || len(a.Data) == 0) {
		// A configure command of this cluster wrote the policy after (or
		// instead of) the adoption: it carries no provenance. Say so as a
		// change, which is what it is, rather than as a missing record.
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the DNS policy "+a.OldID)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && exists && !freed:
		return refuse(AdoptExists, "adopt network-dns: the network "+a.OldID+" already has a DNS policy")
	}
	definition := services.ManagedDNSDefinition{Schema: 1, Tenant: d.Tenant, Network: d.Network, Policy: d.Policy}
	if len(a.Data) == 0 {
		// Taking the adoption back: the policy it made is disabled, as the
		// configure command disables one (its members stay reserved).
		definition.Policy = old.Definition.Policy
		definition.Policy.Enabled = false
		definition.RetainReserved = true
	}
	payload, err := json.Marshal(definition)
	if err != nil {
		return nil, state.Invalid
	}
	inner := op
	inner.Change.Payload = payload
	inner.Change.Expected = object.Revision
	writes, err := p.configureManagedDNS(s, inner)
	if err != nil || writes[key] == nil {
		p.note("the DNS policy adoption is refused: " + errText(err))
		return refuse(AdoptCheckRefused, "adopt network-dns: "+a.OldID+" does not fit this cluster (the network, its member nodes, or the policy's rules)")
	}
	var source ManagedDNSSource
	if json.Unmarshal(writes[key], &source) != nil {
		return nil, state.Invalid
	}
	written, _ := json.Marshal(source.Definition)
	source.Adopted = &services.ManagedDNSAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Written: sha256.Sum256(written)}
	if len(a.Data) == 0 {
		source.Adopted.ExportDigest = old.Adopted.ExportDigest
		source.Adopted.OldRevision = old.Adopted.OldRevision
		source.Adopted.TakenBack = true
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return nil, state.Invalid
	}
	return map[string][]byte{key: raw}, state.Applied
}

// AdoptedNetworkDNS lists the DNS policies registered from an export, by old
// ID (tenant/network).
func (p Policy) AdoptedNetworkDNS(s state.State) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	sources, err := p.ManagedDNS(s)
	if err != nil {
		return nil, err
	}
	for _, src := range sources {
		if src.Adopted != nil && !src.Adopted.TakenBack {
			out[src.Adopted.OldID] = AdoptedItem{Digest: src.Adopted.ExportDigest, NewID: src.Definition.Tenant + "/" + src.Definition.Network}
		}
	}
	return out, nil
}

func splitNetworkID(id string) (tenant, network string, ok bool) {
	for i := 0; i < len(id); i++ {
		if id[i] == '/' {
			return id[:i], id[i+1:], i > 0 && i+1 < len(id)
		}
	}
	return "", "", false
}

func errText(err error) string {
	if err == nil {
		return "no policy written"
	}
	return err.Error()
}
