// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/nodeengine"

// NodeEngineQuery names the node; Disk also asks for the size of the engine's
// data directory.
type NodeEngineQuery struct {
	Node string
	Disk bool `json:",omitempty"`
}

// NodeEngineMethod reads one node's container engine over SFCP NodeEngine
// (purpose 50). System administrators only.
var NodeEngineMethod = Method[NodeEngineQuery, nodeengine.Reply]{Name: "node-engine"}

// NodeEngineChangeMethod changes one node's engine settings or restarts it.
// The request reaches that node as the user signed it. System
// administrators only.
var NodeEngineChangeMethod = Method[nodeengine.Change, nodeengine.ChangeResult]{Name: "node-engine-change"}
