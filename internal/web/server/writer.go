// SPDX-License-Identifier: Apache-2.0

package server

import "context"

// automatic gives the context for work nobody started by hand: it ends with
// the turn as writer. false when this server is not the writer. What a person
// starts keeps its own context.
func (s *Server) automatic() (context.Context, context.CancelFunc, bool) {
	if s.opt.Writer == nil {
		ctx, cancel := context.WithCancel(context.Background())
		return ctx, cancel, true
	}
	return s.opt.Writer(context.Background())
}

// isWriter reports whether this server may write at the providers now.
func (s *Server) isWriter() bool {
	_, release, ok := s.automatic()
	if ok {
		release()
	}
	return ok
}

// writerTurn keeps the context of the current turn as writer: the automatic
// work runs under it and is cut off when the turn ends.
type writerTurn struct {
	s      *Server
	parent context.Context
	ctx    context.Context
	cancel context.CancelFunc
}

func (s *Server) writerTurn(ctx context.Context) *writerTurn {
	return &writerTurn{s: s, parent: ctx}
}

// next gives the context to work under, false when this server is not the
// writer.
func (t *writerTurn) next() (context.Context, bool) {
	if t.s.opt.Writer == nil {
		return t.parent, true
	}
	if t.ctx != nil && t.ctx.Err() == nil {
		return t.ctx, true
	}
	t.stop()
	ctx, cancel, ok := t.s.opt.Writer(t.parent)
	if !ok {
		return nil, false
	}
	t.ctx, t.cancel = ctx, cancel
	return ctx, true
}

func (t *writerTurn) stop() {
	if t.cancel != nil {
		t.cancel()
		t.ctx, t.cancel = nil, nil
	}
}
