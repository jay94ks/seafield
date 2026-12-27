// SPDX-License-Identifier: Apache-2.0

package services

import (
	"crypto/sha256"
	"encoding/base32"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// ManagedDNSDefinition is tenant management policy. It contains neither app
// registrations nor native readiness. Its source is committed by control.
type ManagedDNSDefinition struct {
	Schema          uint8
	Tenant, Network string
	Policy          ManagedDNSPolicy
	// Explicit opt-in keeps old committed refusals replayable. This only
	// selects validation of an existing disabled policy's reserved members.
	RetainReserved bool `json:",omitempty" yaml:"retain_reserved,omitempty"`
}

// ManagedDNSSource is the committed policy envelope shared by planning and
// control. It carries configuration, never a native readiness receipt.
type ManagedDNSSource struct {
	Schema     uint8
	Cluster    [32]byte
	Principal  string
	Definition ManagedDNSDefinition
	// Adopted says which export item made this policy, and the digest of the
	// definition it wrote, so a second import can tell that nobody changed it.
	Adopted *ManagedDNSAdopted `json:",omitempty"`
}

// ManagedDNSAdopted is the provenance of a policy registered from an export.
type ManagedDNSAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	// Written is the SHA-256 of the definition the adoption stored.
	Written [32]byte
	// TakenBack says a later import took the adoption back (the policy was
	// disabled). The record is then no longer an adoption: it is not listed,
	// and the next item for it is a first adoption while nobody changed the
	// policy since (Written still matches).
	TakenBack bool `json:",omitempty"`
}

type ManagedDNSPolicy struct {
	Enabled, Reverse bool
	Zone, ClientZone string
	TTL, NegativeTTL uint32
	Transports       []string
	// UpstreamMode is UpstreamsFollow (the tenant's and cluster's upstream
	// DNS setting) or UpstreamsOwn (Upstreams replaces them). The list
	// actually used is chosen per asking app at query time, never here.
	UpstreamMode                                  string `json:",omitempty"`
	Upstreams                                     []netip.AddrPort
	MaxQueries, MaxCacheEntries, MaxResponseBytes int
	MaxConnections, RequestTimeoutMS              int
	// Records are the names added by hand (DNSRecord), at most MaxDNSRecords.
	Records []DNSRecord `json:",omitempty"`
}

// DNSRegistration is derived from an original committed Task and its exact
// address reservations. The caller verifies that Task/Binding/current source;
// this core checks the same authority book and prevents cross-app name claims.
type DNSRegistration struct {
	Tenant, Network, App, Service string
	Task                          string `json:",omitempty"` // exact replica key; omitted for historical singleton registrations
	Aliases                       []string
	Addresses                     []DNSAddressReference
}

type DNSAddressReference struct {
	Endpoint   string
	Generation uint64
}

// ManagedDNSPlan is public metadata for the existing local DNSOwner. BridgeKey
// still needs the exact committed generation, native readback and fresh permit.
type ManagedDNSPlan struct {
	Node, BridgeKey                  string
	Owner                            [32]byte
	Config                           DNSConfig
	MaxConnections, RequestTimeoutMS int
}

const ManagedDNSPrefix = "control/network-services/dns/"

// DefaultDNSTTL and DefaultDNSNegativeTTL are the TTLs (seconds) a new
// managed DNS policy gets when its writer names none. TTL is also the most
// a forwarded answer is cached and passed on for: apps on the network find
// each other by name, and a moved service is found again within 10 seconds.
const (
	DefaultDNSTTL         = 10
	DefaultDNSNegativeTTL = 5
)

func ManagedDNSKey(tenant, name string) string {
	if !id(tenant) || !id(name) {
		return ""
	}
	return ManagedDNSPrefix + tenant + "/" + name
}

func ManagedDNSServiceID(tenant, name, pool string) string {
	h := sha256.Sum256([]byte("sfc-managed-dns-service-1\x00" + tenant + "/" + name + "/" + pool))
	return "d" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:]))
}

// Plans reuses the existing DNS projection validator and address authority.
// No clock, allocation, state write, native I/O or inferred Task generation.
// A failure returns no partial owner plans.
func (d ManagedDNSDefinition) Plans(c access.Catalog, n tenancy.Networks, a Authority, actor string, source uint64, serial uint32, registrations []DNSRegistration) ([]ManagedDNSPlan, error) {
	return d.plans(c, n, a, actor, source, serial, registrations, false, false)
}

// PlansLeaving is Plans for a cluster that has network-leave-dns-v1: a member
// that is leaving (Draining) is left out of the plans and of the DNS members;
// the others keep serving, and its own DNS source closes through the leave.
func (d ManagedDNSDefinition) PlansLeaving(c access.Catalog, n tenancy.Networks, a Authority, actor string, source uint64, serial uint32, registrations []DNSRegistration) ([]ManagedDNSPlan, error) {
	return d.plans(c, n, a, actor, source, serial, registrations, false, true)
}

// RetainedPlans reconstructs an already committed policy while its unchanged
// networks have reserved candidates. It grants no new policy/native use; the
// control consumer must still match original source and Bridge references.
func (d ManagedDNSDefinition) RetainedPlans(c access.Catalog, n tenancy.Networks, a Authority, actor string, source uint64, serial uint32, registrations []DNSRegistration) ([]ManagedDNSPlan, error) {
	return d.plans(c, n, a, actor, source, serial, registrations, true, false)
}

// RetainedPlansLeaving is RetainedPlans with the leaving members left out
// (see PlansLeaving).
func (d ManagedDNSDefinition) RetainedPlansLeaving(c access.Catalog, n tenancy.Networks, a Authority, actor string, source uint64, serial uint32, registrations []DNSRegistration) ([]ManagedDNSPlan, error) {
	return d.plans(c, n, a, actor, source, serial, registrations, true, true)
}

func (d ManagedDNSDefinition) plans(c access.Catalog, n tenancy.Networks, a Authority, actor string, source uint64, serial uint32, registrations []DNSRegistration, retained, leaving bool) ([]ManagedDNSPlan, error) {
	p := d.Policy
	if d.Schema != 1 || ManagedDNSKey(d.Tenant, d.Network) == "" || source == 0 || serial == 0 || n.Cluster() != a.Cluster() || len(registrations) > maxRecords || p.MaxConnections < 1 || p.MaxConnections > 4096 || p.RequestTimeoutMS < 1 || p.RequestTimeoutMS > 60000 || len(p.Transports) != 2 || !slices.Contains(p.Transports, "udp") || !slices.Contains(p.Transports, "tcp") {
		return nil, ErrProtocol
	}
	if !validOwnUpstreams(p) {
		return nil, ErrProtocol
	}
	rows, err := n.TUNSources(d.Tenant, d.Network)
	if err != nil || len(rows) > 16 {
		return nil, ErrProtocol
	}
	zone, err := Domain(p.Zone)
	if err != nil {
		return nil, err
	}
	names, err := d.registrationNames(zone, registrations)
	if err != nil {
		return nil, err
	}
	records, err := d.policyRecords(zone)
	if err != nil {
		return nil, err
	}
	records, _ = splitDNSRecords(records, names)
	for _, name := range names {
		allocation, found := a.AddressBook().Allocation(name.Endpoint)
		if !found || allocation.Generation != name.Generation || allocation.Address.Is4() != strings.HasSuffix(name.Endpoint, "/0") {
			return nil, ErrProtocol
		}
	}
	// A leaving (Draining) member does not serve: with leaving set its plan is
	// the retiring form (disabled), like a disabled policy, so its own DNS
	// instance retires and closes through the existing ReferenceClose path and
	// the leave can finish; the others serve without it.
	members, allMembers := make([]string, 0, len(rows)), make([]string, 0, len(rows))
	leavingPrefix := map[string]bool{}
	for _, row := range rows {
		draining := row.Network.Draining
		if draining && !leaving || !retained && row.Network.PendingChange != 0 {
			return nil, ErrProtocol
		}
		allMembers = append(allMembers, row.Network.ID)
		if draining {
			leavingPrefix[d.Tenant+"/"+row.Network.ID+"/"] = true
			continue
		}
		members = append(members, row.Network.ID)
	}
	slices.Sort(members)
	slices.Sort(allMembers)
	servedNames := names
	if len(leavingPrefix) != 0 {
		servedNames = nil
		for _, name := range names {
			allocation, _ := a.AddressBook().Allocation(name.Endpoint)
			leaves := false
			for prefix := range leavingPrefix {
				leaves = leaves || strings.HasPrefix(allocation.Pool, prefix)
			}
			if !leaves {
				servedNames = append(servedNames, name)
			}
		}
	}
	var out []ManagedDNSPlan
	for _, row := range rows {
		retiring := row.Network.Draining
		for _, pool := range row.Network.Pools {
			cfg := DNSConfig{Tenant: d.Tenant, ID: ManagedDNSServiceID(d.Tenant, d.Network, pool.ID), Network: row.Network.ID, Pool: pool.ID, Source: source, Serial: serial, Enabled: p.Enabled && !retiring, Reverse: p.Reverse, Zone: zone, ClientZone: p.ClientZone, TTL: p.TTL, NegativeTTL: p.NegativeTTL, QuerySeconds: uint32((p.RequestTimeoutMS+999)/1000) + 1, MaxQueries: p.MaxQueries, MaxCacheEntries: p.MaxCacheEntries, MaxResponseBytes: p.MaxResponseBytes, Members: slices.Clone(members), Names: slices.Clone(servedNames), Records: slices.Clone(records)}
			build := buildDNS
			if retiring {
				cfg.Members, cfg.Names = slices.Clone(allMembers), slices.Clone(names)
				build = buildRetiringDNS
			}
			projection, err := build(c, n, a, actor, cfg)
			if err != nil {
				return nil, err
			}
			out = append(out, ManagedDNSPlan{Node: row.Network.Node, BridgeKey: row.BridgeKey, Owner: row.Network.Owner, Config: ownDNSConfig(projection.Config), MaxConnections: p.MaxConnections, RequestTimeoutMS: p.RequestTimeoutMS})
		}
	}
	slices.SortFunc(out, func(a, b ManagedDNSPlan) int {
		return strings.Compare(a.Config.Network+"/"+a.Config.Pool, b.Config.Network+"/"+b.Config.Pool)
	})
	return out, nil
}

func (d ManagedDNSDefinition) registrationNames(zone string, registrations []DNSRegistration) ([]DNSName, error) {
	owners := map[string]string{}
	services := map[string]bool{}
	var out []DNSName
	for _, r := range registrations {
		if r.Tenant != d.Tenant || r.Network != d.Network || !id(r.App) || !id(r.Service) || len(r.Aliases) > 32 || len(r.Addresses) < 1 || len(r.Addresses) > 2 {
			return nil, ErrProtocol
		}
		owner := r.App + "/" + r.Service
		task := "workload/task/" + r.Tenant + "/" + r.App + "/" + r.Service
		if r.Task != "" {
			parts := strings.Split(strings.TrimPrefix(r.Task, task+"/"), "/")
			if !strings.HasPrefix(r.Task, task+"/") || len(parts) != 2 || !node(parts[0]) || !strings.HasPrefix(parts[1], "r") {
				return nil, ErrProtocol
			}
			ordinal, err := strconv.ParseUint(strings.TrimPrefix(parts[1], "r"), 10, 32)
			if err != nil || ordinal == 0 || ordinal > 128 || parts[1] != "r"+strconv.FormatUint(ordinal, 10) {
				return nil, ErrProtocol
			}
			task = r.Task
		}
		if services[task] {
			return nil, ErrProtocol
		}
		services[task] = true
		labels := append([]string{r.Service + "." + r.App}, r.Aliases...)
		var names []string
		localNames := map[string]bool{}
		for _, label := range labels {
			name, err := canonicalName(label, zone)
			if err != nil || localNames[name] || owners[name] != "" && owners[name] != owner {
				return nil, ErrProtocol
			}
			localNames[name] = true
			owners[name] = owner
			names = append(names, name)
		}
		endpoints := map[string]bool{}
		families := map[string]bool{}
		prefix := task + "/"
		for _, address := range r.Addresses {
			parts := strings.Split(strings.TrimPrefix(address.Endpoint, prefix), "/")
			if !strings.HasPrefix(address.Endpoint, prefix) || len(parts) != 2 || !id(parts[0]) || parts[1] != "0" && parts[1] != "1" || address.Generation == 0 || endpoints[address.Endpoint] || families[parts[1]] {
				return nil, ErrProtocol
			}
			endpoints[address.Endpoint] = true
			families[parts[1]] = true
			for _, name := range names {
				if len(out) >= maxRecords {
					return nil, ErrProtocol
				}
				out = append(out, DNSName{Name: name, Endpoint: address.Endpoint, Generation: address.Generation})
			}
		}
	}
	slices.SortFunc(out, func(a, b DNSName) int {
		return strings.Compare(a.Name+"\x00"+a.Endpoint, b.Name+"\x00"+b.Endpoint)
	})
	return out, nil
}

// Names is the name set a managed DNS serves for registrations (the same
// one its plans carry), for reading back. It allocates and checks nothing
// beyond the registrations' own shape.
func (d ManagedDNSDefinition) Names(registrations []DNSRegistration) ([]DNSName, error) {
	zone, err := Domain(d.Policy.Zone)
	if err != nil {
		return nil, err
	}
	return d.registrationNames(zone, registrations)
}
