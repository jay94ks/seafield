// SPDX-License-Identifier: Apache-2.0

package logstore

import (
	"context"
	"errors"
)

// Bulk is the engine's answer to one purpose 33 bulk request.
type Bulk struct {
	Count       int
	First, Last uint64
	Body        []byte // records in the segment record encoding
}

// Engine is the engine side the fetcher needs (purpose 33 and 34 over the
// engine session).
type Engine interface {
	Bulk(ctx context.Context, container string, after uint64, maxBytes int) (Bulk, error)
	Ack(ctx context.Context, container string, upto uint64) error
}

// BulkBytes is how much one fetch asks for.
const BulkBytes = 4 << 20

// take moves one bulk of container id from the engine into the store: stored,
// then acked. It returns how many records the engine answered with and the
// sequence number to ask after next.
func (s *Store) take(ctx context.Context, e Engine, id string, meta Meta, after uint64) (int, uint64, error) {
	b, err := e.Bulk(ctx, id, after, BulkBytes)
	if err != nil {
		return 0, after, err
	}
	if b.Count == 0 {
		// Nothing after `after`: the engine may still hold records the
		// store already has (an ack lost to a crash).
		if after > 0 {
			err = e.Ack(ctx, id, after)
		}
		return 0, after, err
	}
	recs, err := Decode(b.Body)
	if err != nil {
		return 0, after, err
	}
	if len(recs) != b.Count {
		return 0, after, errors.New("logstore: bulk count does not match its body")
	}
	last, err := s.Append(id, meta, recs)
	if err != nil {
		return 0, after, err
	}
	if err := e.Ack(ctx, id, last); err != nil {
		return 0, after, err
	}
	return len(recs), last, nil
}

// Catch takes one bulk the engine holds for container id, so a read right
// after a write sees the line although its event has not been handled yet. It
// is one bulk, not all: a container that keeps writing must not hold the read.
func (s *Store) Catch(ctx context.Context, e Engine, id string, meta Meta) error {
	_, _, err := s.take(ctx, e, id, meta, s.Last(id))
	return err
}

// Fetch takes everything the engine holds for container id after what the
// store already has, stores it and acks it, until the engine answers an
// empty bulk. It is what a seafield.logs event (or a rescan after an engine
// boot change) runs. The ack follows the store write, so a crash in between
// fetches the same records again and Append skips them.
func (s *Store) Fetch(ctx context.Context, e Engine, id string, meta Meta) (int, error) {
	total := 0
	after := s.Last(id)
	for {
		n, last, err := s.take(ctx, e, id, meta, after)
		if err != nil || n == 0 {
			return total, err
		}
		total += n
		after = last
	}
}
