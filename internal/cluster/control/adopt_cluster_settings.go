// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// Adoption of the checker policies of tenants and of the access settings of
// an older cluster: who may use a node's CLI, the clock window, the token
// lifetimes and the volume file folder grants.
const (
	AdoptCheckerPolicyAction = "adopt-checker-policies"
	AdoptAccessSettingAction = "adopt-access-settings"
)

// CheckerPolicyAdoption is the Data of a "checker-policies" item: the current
// checker policy of one tenant.
type CheckerPolicyAdoption struct {
	Tenant      string
	Enabled     bool
	SourceBytes uint64
	Execution   checker.ExecutionPolicy
}

// AccessSettingAdoption is the Data of an "access-settings" item. Setting is
// "node-cli", "clock", "tokens" or "volume-file-grant"; User is the account's
// ID in the old cluster.
type AccessSettingAdoption struct {
	Setting             string
	DisableNodeCLI      bool   `json:",omitempty"`
	SkewSeconds         int64  `json:",omitempty"`
	AccessTokenSeconds  int64  `json:",omitempty"`
	RefreshTokenSeconds int64  `json:",omitempty"`
	Tenant              string `json:",omitempty"`
	App                 string `json:",omitempty"`
	Volume              string `json:",omitempty"`
	Prefix              string `json:",omitempty"`
	User                string `json:",omitempty"`
}

func checkerPolicyContent(x checker.TenantPolicy) checker.TenantPolicy {
	x.Revision = 0
	return x
}

// adoptCheckerPolicy applies one "checker-policies" item to the lifecycle
// book: it sets the tenant's policy as set-lifecycle-policy does.
func (p Policy) adoptCheckerPolicy(users access.Catalog, book checker.Catalog, actor string, change Change) (checker.Catalog, map[string][]byte, state.Code) {
	fail := func(w map[string][]byte, code state.Code) (checker.Catalog, map[string][]byte, state.Code) {
		return book, w, code
	}
	refuse := func(reason string) (checker.Catalog, map[string][]byte, state.Code) {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt checker-policies: "+reason))
	}
	a, refused, code := adoptionOf(change, "checker-policies")
	if code != state.Applied {
		return fail(refused, code)
	}
	tenant := a.OldID
	current, found := book.Policy(tenant, 0)
	var rec *adoptedSetting
	if prov, ok := book.Adoption(tenant); ok && found {
		rec = &adoptedSetting{ExportDigest: prov.ExportDigest, OldRevision: prov.OldRevision, Changed: writtenDigest(checkerPolicyContent(current)) != prov.Written}
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the checker policy of "+tenant)
	switch {
	case verdict == settingRefused:
		return fail(w, code)
	case verdict == settingNew && found:
		return fail(refuseAdopt(AdoptExists, "adopt checker-policies: the tenant "+tenant+" already has a checker policy"))
	}
	if len(a.Data) == 0 {
		next, err := book.DropAdopted(tenant)
		if err != nil {
			return refuse("the tenant " + tenant + " has checker scripts or accepted pins that need the policy")
		}
		return next, nil, state.Applied
	}
	var d CheckerPolicyAdoption
	if !strictAdoptData(a.Data, &d) || d.Tenant != tenant {
		return fail(refuseAdopt(AdoptDigestMismatch, "adopt checker-policies: the item's data is not the policy of "+tenant))
	}
	if _, ok := users.Tenant(tenant); !ok {
		return refuse("the tenant " + tenant + " is not adopted yet")
	}
	next, err := book.SetPolicy(users, actor, current.Revision, checker.TenantPolicy{Tenant: tenant, Enabled: d.Enabled, SourceBytes: d.SourceBytes, Execution: d.Execution})
	switch {
	case errors.Is(err, access.ErrDenied):
		return fail(nil, state.Forbidden)
	case err != nil:
		return refuse("the policy of " + tenant + " is not one this cluster accepts")
	}
	written, _ := next.Policy(tenant, 0)
	next, err = next.WithAdoption(tenant, checker.Provenance{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Written: writtenDigest(checkerPolicyContent(written))})
	if err != nil {
		return fail(nil, state.Invalid)
	}
	return next, nil, state.Applied
}

// AdoptedCheckerPolicies lists the policies registered from an export.
func (p Policy) AdoptedCheckerPolicies(s state.State) (map[string]AdoptedItem, error) {
	book, err := p.Lifecycles(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for tenant, prov := range book.Adoptions() {
		out[prov.OldID] = AdoptedItem{Digest: prov.ExportDigest, NewID: tenant}
	}
	return out, nil
}

// accessSetting is one access setting as this cluster has it now. set says
// that someone changed it from the default (or that the grant exists).
func accessSetting(c access.Catalog, d AccessSettingAdoption) (content AccessSettingAdoption, set bool) {
	content = AccessSettingAdoption{Setting: d.Setting}
	switch d.Setting {
	case "node-cli":
		x := c.NodeCLI()
		content.DisableNodeCLI, set = x.DisableNodeCLIOperation, x.Revision != 0
	case "clock":
		x := c.Clock()
		content.SkewSeconds, set = x.SkewSeconds, x.Revision != 0
	case "tokens":
		x := c.Access()
		content.AccessTokenSeconds, content.RefreshTokenSeconds, set = x.AccessTokenSeconds, x.RefreshTokenSeconds, x.Revision != 0
	case "volume-file-grant":
		content.Tenant, content.App, content.Volume, content.Prefix, content.User = d.Tenant, d.App, d.Volume, d.Prefix, d.User
		for _, g := range c.VolumeFileGrants(d.Tenant, d.User, "", d.Volume) {
			if g.App == d.App && g.Prefix == d.Prefix {
				set = true
			}
		}
	}
	return content, set
}

// grantTarget splits a "volume-file-grant/tenant/app/volume/user/prefix" ID.
func grantTarget(oldID string) (AccessSettingAdoption, bool) {
	parts := strings.SplitN(oldID, "/", 6)
	if len(parts) != 6 || parts[0] != "volume-file-grant" {
		return AccessSettingAdoption{}, false
	}
	return AccessSettingAdoption{Setting: parts[0], Tenant: parts[1], App: parts[2], Volume: parts[3], User: parts[4], Prefix: parts[5]}, true
}

// adoptAccessSetting applies one "access-settings" item to the account
// catalog, through the same setters as the set commands.
func (p Policy) adoptAccessSetting(s state.State, c access.Catalog, change Change) (map[string][]byte, state.Code) {
	refuse := func(reason string) (map[string][]byte, state.Code) {
		return refuseAdopt(AdoptCheckRefused, "adopt access-settings: "+reason)
	}
	a, refused, code := adoptionOf(change, "access-settings")
	if code != state.Applied {
		return refused, code
	}
	var d AccessSettingAdoption
	if len(a.Data) != 0 {
		if !strictAdoptData(a.Data, &d) {
			return refuseAdopt(AdoptDigestMismatch, "adopt access-settings: the item's data is not a setting")
		}
		want := d.Setting
		if d.Setting == "volume-file-grant" {
			want = d.Setting + "/" + d.Tenant + "/" + d.App + "/" + d.Volume + "/" + d.User + "/" + d.Prefix
		}
		if a.OldID != want {
			return refuseAdopt(AdoptDigestMismatch, "adopt access-settings: the item's data is not the setting "+a.OldID)
		}
	} else if g, ok := grantTarget(a.OldID); ok {
		d = g
	} else {
		d.Setting = a.OldID
	}
	if d.Setting != "node-cli" && d.Setting != "clock" && d.Setting != "tokens" && d.Setting != "volume-file-grant" {
		return refuse("this cluster has no setting " + d.Setting)
	}
	// The account of a grant has this cluster's ID, which the adopted users
	// give.
	if d.Setting == "volume-file-grant" {
		id := ""
		for _, u := range c.AdoptedUsers() {
			if u.Adopted.OldID == d.User {
				id = u.ID
			}
		}
		if id == "" {
			return refuse("the account " + d.User + " of " + a.OldID + " is not adopted yet")
		}
		d.User = id
	}
	// The target is the old ID: a grant keeps one record per export item.
	current, set := accessSetting(c, d)
	var rec *adoptedSetting
	if prov, ok := c.AdoptedSetting(a.OldID); ok {
		rec = &adoptedSetting{ExportDigest: prov.ExportDigest, OldRevision: prov.OldRevision, Changed: !set || writtenDigest(current) != prov.Written}
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the access setting "+a.OldID)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && set:
		return refuseAdopt(AdoptExists, "adopt access-settings: "+a.OldID+" is already set in this cluster")
	}
	removal := len(a.Data) == 0
	next := c
	var err error
	actor := change.Principal
	switch d.Setting {
	case "node-cli":
		if removal {
			next, err = c.WithoutNodeCLI(actor)
		} else if next, err = p.nodeKeyContext(s, c); err == nil {
			next, err = next.SetNodeCLI(actor, next.NodeCLI().Revision, d.DisableNodeCLI)
		}
	case "clock":
		if removal {
			next, err = c.WithoutClockSkew(actor)
		} else {
			next, err = c.SetClockSkew(actor, c.Clock().Revision, d.SkewSeconds)
		}
	case "tokens":
		if removal {
			next, err = c.WithoutAccessPolicy(actor)
		} else {
			next, err = c.SetAccessPolicy(actor, c.Access().Revision, access.AccessPolicyChange{AccessTokenSeconds: &d.AccessTokenSeconds, RefreshTokenSeconds: &d.RefreshTokenSeconds})
		}
	case "volume-file-grant":
		v, e := p.Volumes(s)
		if e != nil {
			return nil, state.Invalid
		}
		row, ok := v.entries[volumes.Scope{Tenant: d.Tenant, App: d.App, ID: d.Volume}.Key()]
		if !removal && (!ok || row.State.Deleted()) {
			return refuse("the volume " + d.Volume + " of " + a.OldID + " is not adopted yet")
		}
		next, err = c.SetVolumeFileGrant(actor, c.Revision(), access.VolumeFileFolderGrant{Tenant: d.Tenant, App: d.App, Volume: d.Volume, Prefix: d.Prefix, User: d.User}, removal)
	}
	switch {
	case errors.Is(err, access.ErrDenied):
		return refuse(a.OldID + " is not allowed: the account or the tenant may not hold it")
	case err != nil:
		return refuse(a.OldID + " is not one this cluster accepts")
	}
	record := access.AdoptedSetting{Target: a.OldID}
	if !removal {
		written, _ := accessSetting(next, d)
		record.ExportDigest, record.OldID, record.OldRevision, record.Written = a.Digest, a.OldID, a.OldRevision, writtenDigest(written)
	}
	next, err = next.WithAdoptedSetting(record)
	if err != nil {
		return nil, state.Invalid
	}
	return p.checkpoint(s, next)
}

// AdoptedAccessSettings lists the settings registered from an export.
func (p Policy) AdoptedAccessSettings(s state.State) (map[string]AdoptedItem, error) {
	c, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, a := range c.AdoptedSettings() {
		out[a.OldID] = AdoptedItem{Digest: a.ExportDigest, NewID: a.Target}
	}
	return out, nil
}
