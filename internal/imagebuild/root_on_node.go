// SPDX-License-Identifier: Apache-2.0

package imagebuild

import "github.com/jay94ks/seafield/internal/nodestorage"

// rootOnNode is the path of a declared storage root on this node (a
// "<name>:/path" root is its disk's current mount plus the path). The roots
// were opened through the same resolution first, so a disk that is missing
// has already stopped the work; the declared text is returned unchanged then
// and no path under it exists.
func rootOnNode(declared string) string {
	if p, err := nodestorage.ResolveRootPath(declared); err == nil {
		return p
	}
	return declared
}
