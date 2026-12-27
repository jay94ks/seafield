// SPDX-License-Identifier: Apache-2.0

package tree

import "strings"

// Maintenance stands in for an app: while its record is here, every address
// app.yaml built for the app is answered by Target (another app of the same
// tenant) or by Static. Exactly one of the two is set.
type Maintenance struct {
	Target   *Target `json:",omitempty"`
	Static   *Static `json:",omitempty"`
	Revision uint64
}

// MaintenanceValue is maintenance-set.
type MaintenanceValue struct {
	Target *Target `json:",omitempty"`
	Static *Static `json:",omitempty"`
}

// maintenanceChanged prefixes a maintenance record in Result.Changed.
const maintenanceChanged = "maintenance:"

// MaintenanceKey is the record key of an app: tenant/app.
func MaintenanceKey(tenant, app string) string { return tenant + "/" + app }

// MaintenanceOf reports the app a Changed ID names, if it names a
// maintenance record.
func MaintenanceOf(id string) (tenant, app string, ok bool) {
	key, ok := strings.CutPrefix(id, maintenanceChanged)
	if !ok {
		return "", "", false
	}
	tenant, app, ok = strings.Cut(key, "/")
	return tenant, app, ok
}

// MaintenanceFor is the record that stands in for the app that built slot s.
func (t Tree) MaintenanceFor(s Slot) (Maintenance, bool) {
	if s.Auto == nil || s.Owner.Kind != OwnerApp || len(t.Maintenance) == 0 {
		return Maintenance{}, false
	}
	m, ok := t.Maintenance[MaintenanceKey(s.Owner.Tenant, s.Owner.App)]
	return m, ok
}

func validMaintenance(key string, m Maintenance) error {
	tenant, app, ok := strings.Cut(key, "/")
	if !ok || tenant == "" || app == "" {
		return refuse(CodeInvalid, key, "maintenance names an app as tenant/app")
	}
	switch {
	case (m.Target == nil) == (m.Static == nil):
		return refuse(CodeInvalid, key, "maintenance takes a target or a static page")
	case m.Static != nil:
		return validSlot(Slot{Kind: SlotStatic, Static: m.Static, Address: Address{Host: "maintenance.invalid", Path: "/"}})
	case m.Target.Kind != TargetApp || m.Target.Service == "" || m.Target.Port == 0 || m.Target.Name == "":
		return refuse(CodeInvalid, key, "the target is an app service and port")
	case m.Target.Tenant != tenant:
		return refuse(CodeNotOwner, key, "the target app belongs to tenant %q, not %q", m.Target.Tenant, tenant)
	case m.Target.Name == app:
		return refuse(CodeInvalid, key, "an app cannot stand in for itself")
	}
	return nil
}

func (a *applier) maintenance(op Op) error {
	tenant, app, ok := strings.Cut(op.Address, "/")
	if !ok || tenant == "" || app == "" {
		return refuse(CodeInvalid, op.Address, "maintenance names an app as tenant/app")
	}
	own := Owner{Kind: OwnerApp, Tenant: tenant, App: app}
	// A definition only removes its own app's record (the app is gone).
	if a.actor.Auto != nil {
		if op.Op != OpMaintenanceClear || a.actor.Owner != own {
			return refuse(CodeNotOwner, op.Address, "not the owner")
		}
	} else if !a.actor.Admin && (a.actor.Owner.Kind != OwnerTenant || a.actor.Owner.Tenant != tenant) {
		return refuse(CodeNotOwner, op.Address, "not the owner")
	}
	key := MaintenanceKey(tenant, app)
	if op.Op == OpMaintenanceClear {
		if _, ok := a.t.Maintenance[key]; !ok {
			return refuse(CodeSlotUnknown, op.Address, "the app is not in maintenance")
		}
		delete(a.t.Maintenance, key)
	} else {
		v, err := decode[MaintenanceValue](op)
		if err != nil {
			return err
		}
		record := Maintenance{Target: v.Target, Static: v.Static, Revision: a.revision}
		if err := validMaintenance(key, record); err != nil {
			return err
		}
		if a.t.Maintenance == nil {
			a.t.Maintenance = map[string]Maintenance{}
		}
		a.t.Maintenance[key] = record
	}
	a.changed[maintenanceChanged+key] = true
	return nil
}
