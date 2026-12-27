// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// Build sends the adoption of a build policy or context. The item names
// servers and storage roots by name; the payload says the same with this
// cluster's IDs and root references, which the reducer checks against it.
func (x clusterSender) Build(ctx context.Context, a exportbundle.Adoption) (string, string, error) {
	nodes, err := x.Adopted(ctx, "nodes")
	if err != nil {
		return "", "", err
	}
	action, payload, err := buildAdoption(a, func(tenant string, name control.BuildRootName) (imagebuild.NodeRoot, error) {
		node, ok := nodes[name.Node]
		if !ok {
			return imagebuild.NodeRoot{}, fmt.Errorf("the node %s is not adopted yet", name.Node)
		}
		ref, err := storageRoot(ctx, x.s, tenant, nil, node.NewID, name.Root)
		return imagebuild.NodeRoot{Node: node.NewID, Root: ref}, err
	})
	if err != nil {
		return "", "", err
	}
	res, err := x.g.send(x.c, x.s, change{ID: adoptRequestID(a), Summary: "cluster import " + a.Kind + "/" + a.OldID, Action: action, Payload: payload})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

// buildAdoption is the action and payload that adopt one build item, with the
// storage roots that root finds for the item's names.
func buildAdoption(a exportbundle.Adoption, root func(tenant string, name control.BuildRootName) (imagebuild.NodeRoot, error)) (string, any, error) {
	var action string
	var payload any
	switch a.Kind {
	case "image-build-policies":
		action = control.AdoptImageBuildPolicyAction
		p := control.ImageBuildPolicyAdopt{Item: a}
		if len(a.Data) != 0 {
			var d control.BuildPolicyAdoption
			if err := json.Unmarshal(a.Data, &d); err != nil {
				return "", nil, fmt.Errorf("the build policy %s: its data is not a build policy", a.OldID)
			}
			spec := imagebuild.Policy{Schema: 1, Tenant: d.Tenant, Concurrency: d.Concurrency, Seconds: d.Seconds, CPUMillis: d.CPUMillis, MemoryBytes: d.MemoryBytes,
				WorkspaceBytes: d.WorkspaceBytes, CacheBytes: d.CacheBytes, Registry: d.Registry, Platforms: d.Platforms, BuilderImage: d.BuilderImage, Cleanup: d.Cleanup}
			for _, n := range d.Nodes {
				r, err := root(d.Tenant, n)
				if err != nil {
					return "", nil, fmt.Errorf("%s %s: %w", a.Kind, a.OldID, err)
				}
				spec.Nodes = append(spec.Nodes, r)
			}
			p.Spec = &spec
		}
		payload = p
	case "image-build-contexts":
		action = control.AdoptImageBuildContextAction
		p := control.ImageBuildContextAdopt{Item: a}
		if len(a.Data) != 0 {
			var d control.BuildContextAdoption
			if err := json.Unmarshal(a.Data, &d); err != nil {
				return "", nil, fmt.Errorf("the build context %s: its data is not a build context", a.OldID)
			}
			r, err := root(d.Tenant, d.Root)
			if err != nil {
				return "", nil, fmt.Errorf("%s %s: %w", a.Kind, a.OldID, err)
			}
			p.Spec = &imagebuild.ContextSpec{Tenant: d.Tenant, ID: d.ID, Kind: d.Kind, Root: r.Root, Dockerfile: d.Dockerfile, Arguments: d.Arguments,
				Secrets: d.Secrets, Repository: d.Repository, Tags: d.Tags, Platforms: d.Platforms, Git: d.Git}
		}
		payload = p
	}
	return action, payload, nil
}
