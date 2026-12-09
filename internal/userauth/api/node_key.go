// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// NodeKeyStatusQuery names the node to ask (devel/design/node-key.md).
type NodeKeyStatusQuery struct {
	Node string
}

// NodeKeyStatusMethod asks a node, over SFCP purpose 27, whether it holds
// its node key now.
var NodeKeyStatusMethod = Method[NodeKeyStatusQuery, control.NodeKeyStatus]{Name: "node-key-status"}
