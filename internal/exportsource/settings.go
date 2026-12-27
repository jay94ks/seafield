// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// nodeName is the name of the node the old cluster knows by id (control books
// store ids; the new cluster knows names). "*" stands for every server.
func nodeName(names map[string]string, id string) (string, error) {
	if id == "*" {
		return id, nil
	}
	n, ok := names[id]
	if !ok {
		return "", fmt.Errorf("exportsource: node %s is not a member of the cluster", id)
	}
	return n, nil
}

// FirewallRuleData is one operator rule as the new cluster's set command
// takes it. The rule id is not carried: the new cluster numbers its own.
type FirewallRuleData struct {
	Action   string
	Proto    string
	Ports    string   `json:",omitempty"`
	From     []string `json:",omitempty"`
	Comment  string   `json:",omitempty"`
	Required bool     `json:",omitempty"`
}

// FirewallData is the Data of the "cluster-firewall" item: the cluster's
// policy and operator rules. A server's own firewall is node state and is not
// carried.
type FirewallData struct {
	Policy string
	Rules  []FirewallRuleData `json:",omitempty"`
}

// ClusterFirewall converts the cluster firewall. One that still has its
// defaults (policy return, no rules) is not an item.
func ClusterFirewall(s firewall.State) ([]exportbundle.Record, error) {
	if s.Policy == firewall.PolicyReturn && len(s.Rules) == 0 {
		return nil, nil
	}
	d := FirewallData{Policy: s.Policy}
	for _, r := range s.Rules {
		d.Rules = append(d.Rules, FirewallRuleData{Action: r.Action, Proto: r.Proto, Ports: r.Ports, From: append([]string(nil), r.From...), Comment: r.Comment, Required: r.Required})
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return []exportbundle.Record{{OldID: "cluster", OldRevision: max(s.Revision, 1), Data: raw}}, nil
}

// BackupStoreSource is one recorded backup store of the old cluster.
type BackupStoreSource struct {
	Node, Name, Path string
	AllTenants       bool
	Tenants          []string
	Keep             uint32
	Revision         uint64
}

// BackupStoreData is the Data of a "backup-stores" item: what the new
// cluster's add-store command takes. Node is the node's name.
type BackupStoreData struct {
	Node, Name string
	Path       string   `json:",omitempty"`
	AllTenants bool     `json:",omitempty"`
	Tenants    []string `json:",omitempty"`
	Keep       uint32   `json:",omitempty"`
}

// BackupStores converts the recorded stores (a node's default store is
// derived, not recorded, and is not an item).
func BackupStores(all []BackupStoreSource, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, b := range all {
		node, err := nodeName(names, b.Node)
		if err != nil {
			return nil, err
		}
		d := BackupStoreData{Node: node, Name: b.Name, Path: b.Path, AllTenants: b.AllTenants, Tenants: append([]string(nil), b.Tenants...), Keep: b.Keep}
		sort.Strings(d.Tenants)
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: node + "/" + b.Name, OldRevision: max(b.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// QuotaData is the Data of a "quotas" item: one limit an administrator set,
// as the new cluster's node quota command takes it. Tenant "" is the node-wide
// limit. The owner key and revision are the old cluster's and not carried; a
// node's default limit (nobody set one) is not an item.
type QuotaData struct {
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

// Quotas converts the limits an administrator set.
func Quotas(all []tenancy.NodeLimit, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, l := range all {
		if l.Default {
			continue
		}
		node, err := nodeName(names, l.Node)
		if err != nil {
			return nil, err
		}
		d := QuotaData{Tenant: l.Tenant, Node: node, CPU: l.Capacity.CPU, Memory: l.Capacity.Memory, Swap: l.Swap, Networks: l.Networks,
			MaxConsumers: l.MaxConsumers, PacketQueuePackets: l.PacketQueuePackets, PacketQueueBytes: l.PacketQueueBytes,
			MaxIngressInstances: l.MaxIngressInstances, MaxIngressListeners: l.MaxIngressListeners, MaxIngressRequests: l.MaxIngressRequests,
			MaxIngressConnections: l.MaxIngressConnections, IngressBufferBytes: l.IngressBufferBytes}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: l.Tenant + "/" + node, OldRevision: max(l.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// DiagnosticsReadData is the Data of a "diagnostics-read" item: one account
// and the servers it may read ("*" is every server).
type DiagnosticsReadData struct {
	User  string
	Nodes []string
}

// DiagnosticsReads converts the diagnostics read grants, one item per account.
func DiagnosticsReads(all []control.DiagnosticsReadGrant, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, g := range all {
		if len(g.Nodes) == 0 {
			continue
		}
		var nodes []string
		for _, n := range g.Nodes {
			name, err := nodeName(names, n)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, name)
		}
		sort.Strings(nodes)
		raw, err := json.Marshal(DiagnosticsReadData{User: g.User, Nodes: nodes})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: g.User, OldRevision: 1, Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// DNSRecordsData is the Data of a "dns-records" item: the records published
// for one domain, as the new cluster's records command takes them. A slot taken
// from a node's addresses names the node; the owner and generation are the old
// cluster's and not carried.
type DNSRecordsData struct {
	Domain  string
	Records dnsrecords.Records
}

// DNSRecords converts the records of each domain that has any.
func DNSRecords(docs map[string]control.DomainRecords, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for domain, d := range docs {
		if len(d.Records) == 0 {
			continue
		}
		recs := make(dnsrecords.Records, len(d.Records))
		for i, r := range d.Records {
			r.Slots = append([]dnsrecords.Slot(nil), r.Slots...)
			for j, sl := range r.Slots {
				if sl.SourceNode != nil {
					name, err := nodeName(names, *sl.SourceNode)
					if err != nil {
						return nil, err
					}
					sl.SourceNode = &name
					r.Slots[j] = sl
				}
			}
			recs[i] = r
		}
		raw, err := json.Marshal(DNSRecordsData{Domain: domain, Records: recs})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: domain, OldRevision: max(d.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// ImageMergeData is the Data of an "image-merge" item: a server that merges
// image blobs.
type ImageMergeData struct{ Node string }

// ImageMerge converts the servers that have image merging on.
func ImageMerge(on []string, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, id := range on {
		n, err := nodeName(names, id)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(ImageMergeData{Node: n})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: n, OldRevision: 1, Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// NodeShellData is the Data of the "node-shell" item: the node shell policy
// (which servers allow a shell, with which shell and sudo, which accounts may
// open one) as the new cluster's policy command takes it. User names are the
// old cluster's account ids; the new cluster maps them through the adopted
// users. Sessions and readiness reports are live state and not carried.
type NodeShellData struct {
	Enabled     bool
	MaxSessions int
	IdleSeconds int
	Nodes       []access.NodeShellNode  `json:",omitempty"`
	Grants      []access.NodeShellGrant `json:",omitempty"`
}

// NodeShell converts the policy. One that still has its defaults (off, no
// servers, no grants, default limits) is not an item.
func NodeShell(p access.NodeShellPolicy, names map[string]string) ([]exportbundle.Record, error) {
	def := access.DefaultNodeShellPolicy()
	if !p.Enabled && len(p.Nodes) == 0 && len(p.Grants) == 0 && p.MaxSessions == def.MaxSessions && p.IdleSeconds == def.IdleSeconds {
		return nil, nil
	}
	d := NodeShellData{Enabled: p.Enabled, MaxSessions: p.MaxSessions, IdleSeconds: p.IdleSeconds}
	for _, n := range p.Nodes {
		name, err := nodeName(names, n.Node)
		if err != nil {
			return nil, err
		}
		n.Node = name
		d.Nodes = append(d.Nodes, n)
	}
	for _, g := range p.Grants {
		g.Nodes = append([]string(nil), g.Nodes...)
		for i, n := range g.Nodes {
			name, err := nodeName(names, n)
			if err != nil {
				return nil, err
			}
			g.Nodes[i] = name
		}
		d.Grants = append(d.Grants, g)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return []exportbundle.Record{{OldID: "policy", OldRevision: max(p.Revision, 1), Data: raw}}, nil
}

// CheckerPolicyData is the Data of a "checker-policies" item: the current
// checker policy of one tenant (whether scripts run, the source size limit and
// the execution limits), as the new cluster's policy command takes it. Earlier
// versions of the policy are not carried.
type CheckerPolicyData struct {
	Tenant      string
	Enabled     bool
	SourceBytes uint64
	Execution   lifecycle.ExecutionPolicy
}

// CheckerPolicies converts the current policy of each tenant in live (a tenant
// that no longer exists has none).
func CheckerPolicies(c lifecycle.Catalog, live map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, tenant := range c.Tenants() {
		if !live[tenant] {
			continue
		}
		p, ok := c.Policy(tenant, 0)
		if !ok {
			continue
		}
		raw, err := json.Marshal(CheckerPolicyData{Tenant: tenant, Enabled: p.Enabled, SourceBytes: p.SourceBytes, Execution: p.Execution})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: tenant, OldRevision: max(p.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// AccessSettingData is the Data of an "access-settings" item: one setting an
// administrator changed from its default, or one volume file folder grant.
// Setting is "node-cli" (DisableNodeCLI), "clock" (SkewSeconds), "tokens"
// (AccessTokenSeconds, RefreshTokenSeconds; 0 is the default) or
// "volume-file-grant" (Tenant, App, Volume, Prefix, User). The exportable
// setting is not carried: the new cluster starts with export off.
type AccessSettingData struct {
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

// AccessSettings converts the settings that were ever changed (revision above
// 0) and the volume file grants of the tenants in live. User is the old
// cluster's account id; the new cluster maps it through the adopted users.
func AccessSettings(cli access.NodeCLIPolicy, clock access.ClockPolicy, tokens access.AccessPolicy, grants []access.VolumeFileFolderGrant) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	add := func(id string, rev uint64, d AccessSettingData) error {
		raw, err := json.Marshal(d)
		if err != nil {
			return err
		}
		out = append(out, exportbundle.Record{OldID: id, OldRevision: max(rev, 1), Data: raw})
		return nil
	}
	if cli.Revision != 0 {
		if err := add("node-cli", cli.Revision, AccessSettingData{Setting: "node-cli", DisableNodeCLI: cli.DisableNodeCLIOperation}); err != nil {
			return nil, err
		}
	}
	if clock.Revision != 0 {
		if err := add("clock", clock.Revision, AccessSettingData{Setting: "clock", SkewSeconds: clock.SkewSeconds}); err != nil {
			return nil, err
		}
	}
	if tokens.Revision != 0 {
		if err := add("tokens", tokens.Revision, AccessSettingData{Setting: "tokens", AccessTokenSeconds: tokens.AccessTokenSeconds, RefreshTokenSeconds: tokens.RefreshTokenSeconds}); err != nil {
			return nil, err
		}
	}
	for _, g := range grants {
		id := "volume-file-grant/" + g.Tenant + "/" + g.App + "/" + g.Volume + "/" + g.User + "/" + g.Prefix
		if err := add(id, g.Revision, AccessSettingData{Setting: "volume-file-grant", Tenant: g.Tenant, App: g.App, Volume: g.Volume, Prefix: g.Prefix, User: g.User}); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
