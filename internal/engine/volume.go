// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/moby/moby/client"
)

// Engine API calls for Docker volumes (R18 S10). They stay on the Engine
// API (/run/sfe/sfed.sock); purpose 35 runs the other way, from the engine
// to the sfcd volume driver.
//
// sfcd 드라이버 표로 직접 답할 수 있음, 볼륨·비밀값 스레드와 확인: an
// inspect of an sfc-driver volume goes sfcd → engine → sfcd (35 get), so
// sfcd could answer from its own driver table. Whether to drop the round
// trip is the volume thread's call.

// VolumeInspect inspects the volume with this name.
func (c *Client) VolumeInspect(ctx context.Context, name string) (client.VolumeInspectResult, error) {
	return c.API.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
}

// VolumeCreate creates a volume.
func (c *Client) VolumeCreate(ctx context.Context, options client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	return c.API.VolumeCreate(ctx, options)
}

// VolumeRemove removes the volume with this name.
func (c *Client) VolumeRemove(ctx context.Context, name string) error {
	_, err := c.API.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
	return err
}
