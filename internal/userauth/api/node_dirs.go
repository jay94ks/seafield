// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/nodedirs"

// NodeDirsQuery names the node and the directory to list.
type NodeDirsQuery struct {
	Node  string
	Path  string
	After string `json:",omitempty"`
}

// NodeDirsMethod lists the sub-directory names of one directory of a node,
// over SFCP NodeDirs (purpose 42). System administrators only.
var NodeDirsMethod = Method[NodeDirsQuery, nodedirs.Reply]{Name: "node-dirs"}
