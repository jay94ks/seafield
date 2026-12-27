// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network/services"
)

// AppDNSUnavailable filters answers for explicit replicas without releasing
// their committed names, IPAM reservations or retirement references. now is
// supplied by the serving adapter; it is never used in an FSM state transition.
// While a filtered address has an older generation that is still held, the
// answer names that one instead (services.DNSManager.zoneAnswer).
func (p Policy) AppDNSUnavailable(s state.State, config services.DNSConfig, now uint64) ([]services.DNSAddressReference, error) {
	a, err := p.DNSAvailability(s, config.Tenant)
	if err != nil {
		return nil, err
	}
	return a.Unavailable(config, now)
}

// DNSAvailability is the serving evidence of one tenant's Tasks in one state.
// It holds no time: Unavailable judges it at the caller's now, so one value
// serves every name of the tenant until the state changes. Each app is read
// the first time a name asks for it. Safe for concurrent use.
type DNSAvailability struct {
	p       Policy
	s       state.State
	tenant  string
	apps    Apps
	members membership.Directory

	mu    sync.Mutex
	byApp map[string]map[string]dnsReplica
}

// dnsReplica is what a Task's name is judged by, apart from time.
type dnsReplica struct {
	row      taskProjection
	eligible bool
	instance bool
}

// DNSAvailability reads the books of s that judge tenant's names.
func (p Policy) DNSAvailability(s state.State, tenant string) (*DNSAvailability, error) {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return nil, err
	}
	members, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	return &DNSAvailability{p: p, s: s, tenant: tenant, apps: apps, members: members, byApp: map[string]map[string]dnsReplica{}}, nil
}

func (a *DNSAvailability) app(app string) (map[string]dnsReplica, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if rows, loaded := a.byApp[app]; loaded {
		return rows, nil
	}
	rows := map[string]dnsReplica{}
	if entry, exists := a.apps.entries[appKey(a.tenant, app)]; exists {
		candidates, err := acceptedTaskCandidates(a.s, a.apps, entry.Inventory.Scope(), entry.Inventory.Claims())
		if err != nil {
			return nil, err
		}
		for _, row := range candidates {
			r := dnsReplica{row: row, eligible: a.members.WorkKey(a.p.currentResourceKey(a.s, row.goal.Owner, true))}
			var service deployment.ComposeService
			if json.Unmarshal(row.goal.Config, &service) == nil {
				instance, identityErr := deployment.TaskInstanceForKey(a.tenant, app, row.ref.Key, service)
				r.instance = identityErr == nil && instance.Ordinal != 0 && instance.Node == row.goal.Node
			}
			rows[row.ref.Key] = r
		}
	}
	a.byApp[app] = rows
	return rows, nil
}

// Unavailable returns the names of config that are not served at now.
func (a *DNSAvailability) Unavailable(config services.DNSConfig, now uint64) ([]services.DNSAddressReference, error) {
	if now == 0 || config.Tenant != a.tenant {
		return nil, ErrCatalog
	}
	paused := a.members.Pause
	seen := map[services.DNSAddressReference]bool{}
	var unavailable []services.DNSAddressReference
	for _, name := range config.Names {
		parts := strings.Split(name.Endpoint, "/")
		// endpoint = workload/task/tenant/app/service/node/rN/alias/family,
		// without node/rN for a singleton. A singleton's name keeps its
		// publication rule and leaves only while its server is paused.
		if len(parts) != 9 && len(parts) != 7 || parts[0] != "workload" || parts[1] != "task" || parts[2] != config.Tenant {
			continue
		}
		singleton := len(parts) == 7
		key := strings.Join(parts[:len(parts)-2], "/")
		rows, err := a.app(parts[3])
		if err != nil {
			return nil, err
		}
		replica, exists := rows[key]
		row := replica.row
		available := exists && replica.instance && row.ref.Generation == name.Generation && taskCandidateAvailable(a.s, row, now, replica.eligible)
		if singleton {
			// Off while the paused server does not report it healthy.
			available = !exists || !paused(row.goal.Node).Enabled || row.ref.Generation == name.Generation && taskCandidateAvailable(a.s, row, now, true)
		}
		ref := services.DNSAddressReference{Endpoint: name.Endpoint, Generation: name.Generation}
		if !available && !seen[ref] {
			unavailable = append(unavailable, ref)
			seen[ref] = true
		}
	}
	return unavailable, nil
}

func taskCandidateAvailable(s state.State, row taskProjection, now uint64, eligible bool) bool {
	current, o := s.Object(row.ref.Key), row.observation
	return eligible && current.Present && current.Generation == row.ref.Generation && current.Revision == row.ref.Revision && o != nil && row.native != "" && o.Native == row.native && o.Owner == row.goal.Owner && o.Generation == row.ref.Generation && o.Revision == row.ref.Revision && o.AvailableAt(now)
}

// The app health label uses the same serving evidence as DNS, including current
// member isolation. One live instance cannot turn an unavailable peer Healthy.
func (p Policy) ObserveAppReplicaHealth(s state.State, apps Apps, row *AppView, now uint64) error {
	entry, exists := apps.entries[appKey(row.Tenant, row.App)]
	e, active := entry.Inventory.Execution()
	if !exists || !active || e.Status() == "Stopping" || e.Status() == "Closed" {
		return nil
	}
	members, err := p.Members(s)
	if err != nil {
		return err
	}
	candidates, err := acceptedTaskCandidates(s, apps, entry.Inventory.Scope(), entry.Inventory.Claims())
	if err != nil {
		return err
	}
	byKey := map[string]taskProjection{}
	for _, candidate := range candidates {
		byKey[candidate.ref.Key] = candidate
	}
	type count struct{ total, available int }
	groups := map[string]count{}
	for _, step := range e.Steps() {
		if step.Kind != "task" {
			continue
		}
		var service deployment.ComposeService
		if json.Unmarshal(step.Goal, &service) != nil || service.Sfc.Instance == nil {
			continue
		}
		name := service.Sfc.Instance.Service
		group := groups[name]
		group.total++
		if candidate, exists := byKey[step.Key]; exists && taskCandidateAvailable(s, candidate, now, members.WorkKey(p.currentResourceKey(s, candidate.goal.Owner, true))) {
			group.available++
		}
		groups[name] = group
	}
	for _, group := range groups {
		if group.available > 0 && group.available < group.total {
			row.Health = "Degraded"
			return nil
		}
		if group.available == 0 && row.Health == "Healthy" {
			row.Health = "Unknown"
		}
	}
	return nil
}
