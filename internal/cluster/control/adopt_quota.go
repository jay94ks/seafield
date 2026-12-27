// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// AdoptQuotaAction registers one node limit from an export of an older
// cluster. Its payload is exportbundle.Adoption.
const AdoptQuotaAction = "adopt-quota"

// QuotaAdoption is the Data of a "quotas" item: the limit the new cluster's
// set-node-quota takes, without the owner key and revision (the new cluster
// makes those). Tenant "" is the node-wide limit.
type QuotaAdoption struct {
	Tenant, Node          string
	CPU, Memory           uint64
	Swap                  uint64 `json:",omitempty"`
	Networks              uint64
	MaxConsumers          int `json:",omitempty"`
	PacketQueuePackets    int `json:",omitempty"`
	PacketQueueBytes      int `json:",omitempty"`
	MaxIngressInstances   int `json:",omitempty"`
	MaxIngressListeners   int `json:",omitempty"`
	MaxIngressRequests    int `json:",omitempty"`
	MaxIngressConnections int `json:",omitempty"`
	IngressBufferBytes    int `json:",omitempty"`
}

// adoptQuota is the adopt-quota reduction on the resources book. The limit goes
// through the same Set as set-node-quota, so the same rules apply (owner node,
// node-wide limit bounding a tenant's, what is already reserved or held). A
// limit somebody set here is never taken over (ADOPT_EXISTS); the same digest
// again is ADOPT_ALREADY; another digest replaces the recorded adoption only
// under adoptSettingCheck. An item that left the bundle takes its limit back
// (unadoptQuota).
func (p Policy) adoptQuota(s state.State, c access.Catalog, r Resources, op UserOperation) (tenancy.Quotas, state.Code, map[string][]byte) {
	refuse := func(code, reason string) (tenancy.Quotas, state.Code, map[string][]byte) {
		w, rc := state.RefuseCode(code, reason)
		return r.Quotas, rc, w
	}
	a, refused, code := adoptionOf(op.Change, "quotas")
	if code != state.Applied {
		return r.Quotas, code, refused
	}
	if len(a.Data) == 0 {
		return p.unadoptQuota(s, c, r, op, a)
	}
	var d QuotaAdoption
	if !strictAdoptData(a.Data, &d) || a.OldID != d.Tenant+"/"+d.Node {
		return refuse(AdoptDigestMismatch, "adopt quotas: the item's data is not the node limit "+a.OldID)
	}
	if d.Tenant != "" {
		if t, ok := c.Tenant(d.Tenant); !ok || t.Phase == access.TenantDeleted {
			return refuse(AdoptCheckRefused, "adopt quotas: the tenant "+d.Tenant+" of "+a.OldID+" is not adopted yet")
		}
	}
	// The export names the node by its name; the limit is kept under the id of
	// the node adopted for that name.
	node, named := p.adoptedNodeID(s, d.Node)
	if !named {
		return refuse(AdoptCheckRefused, "adopt quotas: the node "+d.Node+" of "+a.OldID+" was not re-registered")
	}
	owner, err := p.nodeOwner(s, node)
	if err != nil {
		return refuse(AdoptCheckRefused, "adopt quotas: the node "+d.Node+" of "+a.OldID+" has not joined this cluster")
	}
	old, exists := r.Quotas.Limit(d.Tenant, node)
	exists = exists && !old.Default && old.Revision != 0
	var rec *adoptedSetting
	switch {
	case exists && old.Adopted != nil:
		rec = &adoptedSetting{ExportDigest: old.Adopted.ExportDigest, OldRevision: old.Adopted.OldRevision}
	case exists && a.Replaces != "":
		// Somebody set the limit here after (or instead of) the adoption: it
		// carries no provenance, which is a change.
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	verdict, w, vcode := adoptSettingCheck(a, rec, "the limit "+a.OldID)
	switch {
	case verdict == settingRefused:
		return r.Quotas, vcode, w
	case verdict == settingNew && exists:
		return refuse(AdoptExists, "adopt quotas: the node "+d.Node+" already has a limit for "+quotaScope(d.Tenant))
	}
	limit := tenancy.NodeLimit{
		Tenant: d.Tenant, Node: node, Owner: owner,
		Capacity: workload.Resources{CPU: d.CPU, Memory: d.Memory}, Swap: d.Swap, Networks: d.Networks,
		MaxConsumers: d.MaxConsumers, PacketQueuePackets: d.PacketQueuePackets, PacketQueueBytes: d.PacketQueueBytes,
		MaxIngressInstances: d.MaxIngressInstances, MaxIngressListeners: d.MaxIngressListeners, MaxIngressRequests: d.MaxIngressRequests,
		MaxIngressConnections: d.MaxIngressConnections, IngressBufferBytes: d.IngressBufferBytes,
	}
	expected := uint64(0)
	if exists {
		expected = old.Revision
	}
	next, err := r.Quotas.Adopt(c, op.Session.User, expected, limit, r.Networks, tenancy.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision})
	switch {
	case errors.Is(err, access.ErrDenied):
		return r.Quotas, state.Forbidden, nil
	case err != nil:
		p.note("the node limit adoption is refused: " + err.Error())
		return refuse(AdoptCheckRefused, "adopt quotas: "+a.OldID+" does not fit this cluster (the node-wide limit, what is reserved, or the limit's rules)")
	}
	return next, state.Applied, nil
}

func quotaScope(tenant string) string {
	if tenant == "" {
		return "the whole node"
	}
	return "tenant " + strings.TrimSpace(tenant)
}

// AdoptedQuotas lists the node limits registered from an export, by old ID
// (tenant/node).
func (p Policy) AdoptedQuotas(r Resources) map[string]AdoptedItem {
	out := map[string]AdoptedItem{}
	for _, l := range r.Quotas.Limits() {
		if l.Adopted != nil {
			out[l.Adopted.OldID] = AdoptedItem{Digest: l.Adopted.ExportDigest, NewID: l.Tenant + "/" + l.Node}
		}
	}
	return out
}

// unadoptQuota is the removal of an adopted limit: the item is gone from the
// new export (a tenant or a server was removed between two exports). The stored
// limit is deleted, so the server has its default limit again, only when nobody
// changed it since and nothing is reserved or held under it. An id is
// tenant/node, node-wide ones /node.
func (p Policy) unadoptQuota(s state.State, c access.Catalog, r Resources, op UserOperation, a exportbundle.Adoption) (tenancy.Quotas, state.Code, map[string][]byte) {
	refuse := func(code, reason string) (tenancy.Quotas, state.Code, map[string][]byte) {
		w, rc := state.RefuseCode(code, reason)
		return r.Quotas, rc, w
	}
	tenant, name, ok := strings.Cut(a.OldID, "/")
	if !ok || name == "" {
		return refuse(AdoptDigestMismatch, "adopt quotas: "+a.OldID+" is not a node limit")
	}
	node, named := p.adoptedNodeID(s, name)
	if !named {
		return refuse(AdoptCheckRefused, "adopt quotas: the node "+name+" of "+a.OldID+" was not re-registered")
	}
	old, stored := r.Quotas.Limit(tenant, node)
	stored = stored && !old.Default && old.Revision != 0
	var rec *adoptedSetting
	switch {
	case stored && old.Adopted != nil:
		rec = &adoptedSetting{ExportDigest: old.Adopted.ExportDigest, OldRevision: old.Adopted.OldRevision}
	case stored:
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	if verdict, w, code := adoptSettingCheck(a, rec, "the limit "+a.OldID); verdict == settingRefused {
		return r.Quotas, code, w
	}
	next, err := r.Quotas.Unadopt(c, op.Session.User, tenant, node, old.Revision, r.Networks)
	switch {
	case errors.Is(err, access.ErrDenied):
		return r.Quotas, state.Forbidden, nil
	case err != nil:
		p.note("the node limit takeback is refused: " + err.Error())
		return refuse(AdoptCheckRefused, "adopt quotas: the limit "+a.OldID+" is in use (something is reserved under it or a network is held on it), so it cannot be taken back")
	}
	return next, state.Applied, nil
}
