// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"strings"

	"github.com/jay94ks/seafield/internal/tenancy"
)

// TaskNetworks is the networks the accepted Task uses, each by its identity
// across servers, with the key of its bridge on the Task's server.
func TaskNetworks(steps []Step, task string) map[string]string {
	out := map[string]string{}
	for _, step := range steps {
		if step.Key != task {
			continue
		}
		for _, dependency := range step.Dependencies {
			bridge := dependency.Key
			if strings.HasPrefix(bridge, "network/reference/") {
				bridge = ""
				for _, source := range steps {
					var ref NetworkReference
					if source.Key == dependency.Key && json.Unmarshal(source.Goal, &ref) == nil {
						bridge = ref.Source.Key
					}
				}
			}
			if !strings.HasPrefix(bridge, "network/bridge/") && !strings.HasPrefix(bridge, tenancy.ManagedNetworkSourcePrefix+"bridge/") {
				continue
			}
			out[bridge[:strings.LastIndexByte(bridge, '/')]] = bridge
		}
	}
	return out
}
