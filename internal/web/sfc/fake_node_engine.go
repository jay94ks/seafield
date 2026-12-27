// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/nodeengine"
)

const fakeNodeFileDigest = "0000000000000000000000000000000000000000000000000000000000000000"

// NodeEngine answers a fixed engine for a server the fake world knows.
func (c *fakeConn) NodeEngine(ctx context.Context, node string, disk bool) (NodeEngineReport, error) {
	if err := c.adminOnly(ctx, "node-engine"); err != nil {
		return NodeEngineReport{}, err
	}
	defer c.unlock()
	settings := NodeEngineSettings{Build: true, Quiet: "500ms", Wait: "5s", LogSize: 64 << 20}
	out := NodeEngineReport{Name: node, Version: "29.0.0", API: "1.52", Boot: "fake-boot", Event: 120, Settings: settings, Applied: settings, FileDigest: fakeNodeFileDigest,
		Containers: []NodeEngineContainer{{ID: "c1", Name: "shop-web-1", OOMKills: 1, CPU: 1.5, Memory: 0, IO: -1, Log: &nodeengine.LogQueue{Bytes: 1 << 20, Limit: 64 << 20, First: 5, Last: 9, Acked: 4, Dropped: 2}}}, LogSince: 1798000000, Images: 3, Volumes: 1, Networks: 2}
	if disk {
		out.Disk = &nodeengine.DiskUse{Images: 3 << 30, Containers: 200 << 20, Volumes: 1 << 30, BuildCache: 512 << 20}
	}
	return out, nil
}

// NodeEngineChange accepts a change without keeping it.
func (c *fakeConn) NodeEngineChange(ctx context.Context, change nodeengine.Change) (nodeengine.ChangeResult, error) {
	if err := c.adminOnly(ctx, "node-engine-change"); err != nil {
		return nodeengine.ChangeResult{}, err
	}
	defer c.unlock()
	out := nodeengine.ChangeResult{Node: change.Node, Action: change.Action}
	if change.Action == nodeengine.ActionPlan {
		out.Sessions = 1
	}
	return out, nil
}
