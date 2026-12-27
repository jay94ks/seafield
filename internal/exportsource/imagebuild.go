// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// BuildRoot names a node storage root by the node's name and the root id,
// which is all the new cluster can resolve (the old cluster's keys and
// generations mean nothing there).
type BuildRoot struct{ Node, Root string }

// BuildPolicyData is the Data of an "image-build-policies" item: the build
// policy of one tenant as the new cluster's policy command takes it.
type BuildPolicyData struct {
	Tenant         string
	Nodes          []BuildRoot
	Concurrency    uint32
	Seconds        uint64
	CPUMillis      uint64
	MemoryBytes    int64
	WorkspaceBytes int64
	CacheBytes     int64
	Registry       string
	Platforms      []string
	BuilderImage   string
	Cleanup        imagebuild.CleanupPolicy
}

// BuildContextData is the Data of an "image-build-contexts" item: the
// definition of one build context. Secrets are named (secret and key), never
// valued; a git context names its credential profile. Uploaded or drafted
// content, versions, build history and caches are not carried.
type BuildContextData struct {
	Tenant, ID, Kind string
	Root             BuildRoot
	Dockerfile       string
	Arguments        map[string]string        `json:",omitempty"`
	Secrets          []imagebuild.SecretMount `json:",omitempty"`
	Repository       string
	Tags             []string
	Platforms        []string
	Git              *imagebuild.GitContext `json:",omitempty"`
}

// BuildPolicies converts the live build policies. names maps a node id of the
// old cluster to its name; live are the tenants that still exist.
func BuildPolicies(all []imagebuild.Policy, revisions map[string]uint64, names map[string]string, live map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, p := range all {
		if !live[p.Tenant] {
			continue
		}
		d := BuildPolicyData{Tenant: p.Tenant, Concurrency: p.Concurrency, Seconds: p.Seconds, CPUMillis: p.CPUMillis, MemoryBytes: p.MemoryBytes,
			WorkspaceBytes: p.WorkspaceBytes, CacheBytes: p.CacheBytes, Registry: p.Registry, Platforms: append([]string(nil), p.Platforms...), BuilderImage: p.BuilderImage, Cleanup: p.Cleanup}
		for _, n := range p.Nodes {
			name, ok := names[n.Node]
			if !ok {
				return nil, fmt.Errorf("exportsource: the build policy of tenant %s names node %s, which is not a member", p.Tenant, n.Node)
			}
			d.Nodes = append(d.Nodes, BuildRoot{Node: name, Root: n.Root.ID})
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: p.Tenant, OldRevision: max(revisions[p.Tenant], 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// BuildContexts converts the live build contexts of live tenants.
func BuildContexts(all []imagebuild.ContextSpec, revisions map[string]uint64, names map[string]string, live map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, c := range all {
		if !live[c.Tenant] {
			continue
		}
		name, ok := names[c.Root.Node]
		if !ok {
			return nil, fmt.Errorf("exportsource: build context %s/%s keeps its files on node %s, which is not a member", c.Tenant, c.ID, c.Root.Node)
		}
		d := BuildContextData{Tenant: c.Tenant, ID: c.ID, Kind: c.Kind, Root: BuildRoot{Node: name, Root: c.Root.ID}, Dockerfile: c.Dockerfile, Arguments: c.Arguments,
			Secrets: c.Secrets, Repository: c.Repository, Tags: append([]string(nil), c.Tags...), Platforms: append([]string(nil), c.Platforms...), Git: c.Git}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		id := c.Tenant + "/" + c.ID
		out = append(out, exportbundle.Record{OldID: id, OldRevision: max(revisions[id], 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
