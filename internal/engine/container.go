// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// Engine API calls for containers and image inspect (R18 S10). They stay on
// the Engine API (/run/sfe/sfed.sock). A method takes an options argument
// only where some caller passes non-zero options.

// ContainerInspect inspects the container with this name or ID.
func (c *Client) ContainerInspect(ctx context.Context, container string) (client.ContainerInspectResult, error) {
	return c.API.ContainerInspect(ctx, container, client.ContainerInspectOptions{})
}

// ContainerCreate creates a container.
func (c *Client) ContainerCreate(ctx context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	return c.API.ContainerCreate(ctx, options)
}

// ContainerStart starts the container with this ID.
func (c *Client) ContainerStart(ctx context.Context, id string) error {
	_, err := c.API.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

// ContainerRemove removes the container with this ID.
func (c *Client) ContainerRemove(ctx context.Context, id string, options client.ContainerRemoveOptions) error {
	_, err := c.API.ContainerRemove(ctx, id, options)
	return err
}

// ImageInspect inspects the local image with this reference or ID.
func (c *Client) ImageInspect(ctx context.Context, image string) (client.ImageInspectResult, error) {
	return c.API.ImageInspect(ctx, image)
}
