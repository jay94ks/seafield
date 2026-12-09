// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// Engine API calls for Docker networks (R18 S10). They stay on the Engine
// API (/run/sfe/sfed.sock); purpose 36 runs the other way, from the engine
// to the sfcd network driver. A method takes an options argument only where
// some caller passes non-zero options.

// NetworkInspect inspects the network with this name or ID.
func (c *Client) NetworkInspect(ctx context.Context, network string) (client.NetworkInspectResult, error) {
	return c.API.NetworkInspect(ctx, network, client.NetworkInspectOptions{})
}

// NetworkCreate creates a network with these options.
func (c *Client) NetworkCreate(ctx context.Context, name string, options client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	return c.API.NetworkCreate(ctx, name, options)
}

// NetworkRemove removes the network with this ID.
func (c *Client) NetworkRemove(ctx context.Context, id string) error {
	_, err := c.API.NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	return err
}

// NetworkList lists the networks the engine knows that match the options.
func (c *Client) NetworkList(ctx context.Context, options client.NetworkListOptions) (client.NetworkListResult, error) {
	return c.API.NetworkList(ctx, options)
}

// DaemonHost is the engine endpoint this client talks to.
func (c *Client) DaemonHost() string { return c.API.DaemonHost() }
