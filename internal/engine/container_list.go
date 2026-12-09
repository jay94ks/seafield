// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// ContainerList lists the containers that match the options (R18 S10).
func (c *Client) ContainerList(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error) {
	return c.API.ContainerList(ctx, options)
}

// ContainerStats reads the container's resource usage.
func (c *Client) ContainerStats(ctx context.Context, id string, options client.ContainerStatsOptions) (client.ContainerStatsResult, error) {
	return c.API.ContainerStats(ctx, id, options)
}

// ContainerWait waits for the container to reach the options' condition.
func (c *Client) ContainerWait(ctx context.Context, id string, options client.ContainerWaitOptions) client.ContainerWaitResult {
	return c.API.ContainerWait(ctx, id, options)
}
