// SPDX-License-Identifier: Apache-2.0

package engine

import cerrdefs "github.com/containerd/errdefs"

// StartRefused reports whether a ContainerStart error is the engine's own
// answer that it did not start the container (for example "runc create
// failed", mapped from its HTTP status), as opposed to no answer (a lost
// connection, a timeout, an engine going away) after which the Start may
// still run.
func StartRefused(err error) bool {
	return cerrdefs.IsInternal(err) || cerrdefs.IsInvalidArgument(err) || cerrdefs.IsConflict(err) || cerrdefs.IsNotFound(err) || cerrdefs.IsFailedPrecondition(err) || cerrdefs.IsPermissionDenied(err)
}
