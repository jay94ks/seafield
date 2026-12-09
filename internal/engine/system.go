// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// Engine API calls about the engine itself (R18 S10).

// Info reads the engine's system information.
func (c *Client) Info(ctx context.Context) (client.SystemInfoResult, error) {
	return c.API.Info(ctx, client.InfoOptions{})
}

// Ping checks that the engine answers.
func (c *Client) Ping(ctx context.Context) (client.PingResult, error) {
	return c.API.Ping(ctx, client.PingOptions{})
}
