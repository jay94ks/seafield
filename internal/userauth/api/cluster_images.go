// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ClusterImagesMethod lists one server's shared image blobs (cluster
// images step 3b): digest, size, reference count and discard time. A
// session that may manage the cluster.
var ClusterImagesMethod = Method[control.ClusterImagesQuery, control.ClusterImagesPage]{Name: "cluster-images"}

// ClusterImagesDiscardMethod removes, now, a server's shared blobs that no
// registry refers to (the web's discard-now, CLI --now). A system
// administrator only.
var ClusterImagesDiscardMethod = Method[control.ClusterImagesDiscard, control.ClusterImagesDiscarded]{Name: "cluster-images-discard"}
