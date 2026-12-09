// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// NetworkConnect connects a container to the network with this ID (R18 S10).
func (c *Client) NetworkConnect(ctx context.Context, networkID string, options client.NetworkConnectOptions) error {
	_, err := c.API.NetworkConnect(ctx, networkID, options)
	return err
}

// NetworkDisconnect disconnects a container from the network with this ID.
func (c *Client) NetworkDisconnect(ctx context.Context, networkID string, options client.NetworkDisconnectOptions) error {
	_, err := c.API.NetworkDisconnect(ctx, networkID, options)
	return err
}
