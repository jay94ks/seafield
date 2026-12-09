// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"
	"io"
	"math"

	"github.com/jay94ks/seafield/internal/engine"
)

// engineImageRequest is a purpose 37 "manifest" or "blob" request: one item
// of a pulled image, read from Offset (seafield/docs/sfcd-socket.md).
type engineImageRequest struct {
	engine.Request
	Repository string
	Digest     string
	Offset     uint64
}

// engineImageReply describes the item; its bytes from Offset follow as
// kind 4 chunks.
type engineImageReply struct {
	engine.Reply
	ContentType string
	Size        int64
}

// engineImageEntries answers the engine from the node's pull tickets. A
// pull path issues a ticket (r.engineImages.Issue) before it asks the
// engine to pull, and releases it when the pull ends.
func (r *Runtime) engineImageEntries() []engine.OpsEntry {
	tickets := r.engineImages
	serve := func(op string) engine.OpsEntry {
		return engine.OpsStreamOp(engine.OpsImage, op, func(ctx context.Context, q engineImageRequest) (engineImageReply, io.ReadCloser, error) {
			return serveEngineImage(ctx, tickets, op, q)
		})
	}
	return []engine.OpsEntry{serve("manifest"), serve("blob")}
}

func serveEngineImage(ctx context.Context, tickets *engine.ImageTickets, op string, q engineImageRequest) (engineImageReply, io.ReadCloser, error) {
	if q.Offset > math.MaxInt64 {
		return engineImageReply{}, nil, engine.OpsRefuse(engine.OpsInvalid, nil)
	}
	a, body, err := tickets.Serve(ctx, engine.ImageQuery{Op: op, Repository: q.Repository, Digest: q.Digest, Offset: int64(q.Offset)})
	switch {
	case errors.Is(err, engine.ErrImageRefused):
		return engineImageReply{}, nil, engine.OpsRefuse(engine.OpsRefused, err)
	case errors.Is(err, engine.ErrImageNotFound):
		return engineImageReply{}, nil, engine.OpsRefuse(engine.OpsNotFound, err)
	case errors.Is(err, engine.ErrImageInvalid):
		return engineImageReply{}, nil, engine.OpsRefuse(engine.OpsInvalid, err)
	case err != nil:
		// The source could not be read now; nothing changed, so the engine
		// may ask again. The engine shows only "not-ready", so say why here.
		logsub.Warnf(logsub.Registry, "engine image %s %s@%s: source not readable: %v", op, q.Repository, q.Digest, err)
		return engineImageReply{}, nil, engine.OpsRefuse(engine.OpsNotReady, err)
	}
	return engineImageReply{ContentType: a.ContentType, Size: a.Size}, body, nil
}
