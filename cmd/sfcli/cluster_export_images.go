// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/exportsnapshot"
)

// registriesByImageStore lists, per server that has a cluster image store, the
// hosted registries on it.
func registriesByImageStore(snap exportsnapshot.Snapshot) (map[string][]string, error) {
	vols, err := snap.Policy.Volumes(snap.State)
	if err != nil {
		return nil, fmt.Errorf("the volume book does not read: %w", err)
	}
	book, err := snap.Policy.Registries(snap.State)
	if err != nil {
		return nil, fmt.Errorf("the registry book does not read: %w", err)
	}
	return groupByImageStore(book.Entries(), func(node string) bool {
		_, has := vols.ClusterImages(node)
		return has
	}), nil
}

// groupByImageStore keeps the live registries of the servers recorded has a
// store for.
func groupByImageStore(entries []control.RegistryEntry, recorded func(node string) bool) map[string][]string {
	out := map[string][]string{}
	for _, e := range entries {
		if e.Deleted || !recorded(e.Spec.Node) {
			continue
		}
		name := e.Spec.ID
		if e.Spec.Tenant != "" {
			name = e.Spec.Tenant + "/" + name
		}
		out[e.Spec.Node] = append(out[e.Spec.Node], name)
	}
	return out
}

// serverNames maps the ID of every server of the snapshot to its name.
func serverNames(snap exportsnapshot.Snapshot) (map[string]string, error) {
	members, err := snap.Policy.Members(snap.State)
	if err != nil {
		return nil, fmt.Errorf("the member list does not read: %w", err)
	}
	out := map[string]string{}
	for _, e := range members.Entries {
		out[e.Peer.ID] = string(config.PeerName(e.Peer))
	}
	return out, nil
}

// nameServers writes each server of a refusal by its name, which the commands
// the refusal gives accept as well as the ID.
func nameServers(refusals []string, names map[string]string) []string {
	var pairs []string
	for id, name := range names {
		if id != "" && name != "" {
			pairs = append(pairs, id, name)
		}
	}
	r := strings.NewReplacer(pairs...)
	for i := range refusals {
		refusals[i] = r.Replace(refusals[i])
	}
	return refusals
}

// sharedImageRefusals says why the registry volumes of a server cannot be
// carried over alone. A registry that shares blobs through the server's
// cluster image store keeps only a marker for each in its own volume, and the
// store is not exported. So a server is refused while its store still has a
// blob a registry refers to, while merging is on there (new blobs would be
// moved out of the volumes again), and when the server cannot say.
func sharedImageRefusals(ctx context.Context, stores map[string][]string, page func(context.Context, control.ClusterImagesQuery) (control.ClusterImagesPage, error)) []string {
	nodes := make([]string, 0, len(stores))
	for node := range stores {
		nodes = append(nodes, node)
	}
	slices.Sort(nodes)
	var out []string
	for _, node := range nodes {
		registries := slices.Clone(stores[node])
		slices.Sort(registries)
		on := strings.Join(registries, ", ")
		got, err := page(ctx, control.ClusterImagesQuery{Node: node})
		if err != nil {
			out = append(out, fmt.Sprintf("server %s (registries %s): its cluster image store cannot be read: %v", node, on, err))
			continue
		}
		// The volume book records a store on this server, so any other answer
		// is a store that cannot be asked now, not the absence of one.
		if got.Code != "ok" {
			out = append(out, fmt.Sprintf("server %s (registries %s): its cluster image store is recorded but not open (%s)", node, on, got.Code))
			continue
		}
		referenced := got.Count - got.Unreferenced
		if referenced == 0 && !got.Merging {
			continue
		}
		why := fmt.Sprintf("%d blobs are only in the cluster image store", referenced)
		if referenced == 0 {
			why = "image merging is on"
		}
		out = append(out, fmt.Sprintf("server %s (registries %s): %s. Turn it off with 'sfcli node image-merge set %s off', stop each of these registries, wait until 'sfcli node image-merge blobs %s' shows no blob a registry refers to, start them again, and export again", node, on, why, node, node))
	}
	return out
}
