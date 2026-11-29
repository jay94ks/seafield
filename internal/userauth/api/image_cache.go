// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagecache"
)

// ImageCachePlanQuery selects a server's cached images to plan a prune.
type ImageCachePlanQuery struct{ Query imagecache.Query }

func (q ImageCachePlanQuery) Valid() bool { return q.Query.Valid(true) }

// ImageCacheStatusQuery names one recorded image prune.
type ImageCacheStatusQuery struct{ Operation string }

func (q ImageCacheStatusQuery) Valid() bool {
	return imagecache.Query{Operation: q.Operation}.Valid(false)
}

// ImageCachePlanMethod asks the server for its cached images and plans
// their removal (system administrator). The plan is checked again on a
// fresh view so no image in use counts fewer references than committed.
var ImageCachePlanMethod = Method[ImageCachePlanQuery, imagecache.Plan]{Name: "image-cache-plan"}

// ImageCacheStatusMethod reads one image prune (system administrator).
var ImageCacheStatusMethod = Method[ImageCacheStatusQuery, control.ImageCacheStatus]{Name: "image-cache-status"}
