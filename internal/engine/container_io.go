// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// Engine API calls that run in or read from a container (R18 S10). Streams
// that must outlive the ordinary RPC timeout use StreamingAPI instead.

// ExecCreate creates an exec in the container with this ID.
func (c *Client) ExecCreate(ctx context.Context, id string, options client.ExecCreateOptions) (client.ExecCreateResult, error) {
	return c.API.ExecCreate(ctx, id, options)
}

// ExecAttach attaches to the exec with this ID.
func (c *Client) ExecAttach(ctx context.Context, execID string, options client.ExecAttachOptions) (client.ExecAttachResult, error) {
	return c.API.ExecAttach(ctx, execID, options)
}

// ContainerStatPath stats a path in the container.
func (c *Client) ContainerStatPath(ctx context.Context, id string, options client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	return c.API.ContainerStatPath(ctx, id, options)
}

// CopyFromContainer reads a path out of the container as a tar stream.
func (c *Client) CopyFromContainer(ctx context.Context, id string, options client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	return c.API.CopyFromContainer(ctx, id, options)
}

// ContainerTop lists the container's processes.
func (c *Client) ContainerTop(ctx context.Context, id string, options client.ContainerTopOptions) (client.ContainerTopResult, error) {
	return c.API.ContainerTop(ctx, id, options)
}
