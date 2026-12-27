// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// oldContainers is what the next deployments of the tenant's apps have to
// stop of the cluster they were exported from: for each app registered from an
// export that no deployment has succeeded for, every node's old owner labels.
// Planning the stop again where nothing runs any more costs nothing. The
// second result is the image digests those apps ran there.
func (p Policy) oldContainers(s state.State, apps Apps, tenant string) (map[string]map[string][]string, map[string][]deployment.AdoptedImage, error) {
	var owners map[string][]string
	var out map[string]map[string][]string
	var images map[string][]deployment.AdoptedImage
	for key := range apps.each() {
		if !strings.HasPrefix(key, tenant+"/") {
			continue
		}
		entry := apps.entry(key)
		if entry.Adopted == nil || entry.Compacted != nil && entry.Compacted.Status == "Succeeded" || entry.Inventory.Deployed() {
			continue
		}
		if owners == nil {
			var err error
			nodes, err := p.AdoptedOldNodes(s)
			if err != nil {
				return nil, nil, err
			}
			owners = map[string][]string{}
			for node, old := range nodes {
				owners[node] = old.Owners
			}
			out = map[string]map[string][]string{}
			images = map[string][]deployment.AdoptedImage{}
		}
		out[entry.Inventory.Scope().App] = owners
		images[entry.Inventory.Scope().App] = entry.Adopted.Images
	}
	return out, images, nil
}
