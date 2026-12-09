// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ImageMerge: the servers that merge identical image blobs (system admin).
func (c *fakeConn) ImageMerge(ctx context.Context) (control.ImageMergeView, error) {
	const m = "image-merge"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.ImageMergeView{}, err
	}
	defer c.unlock()
	if !c.f.w.admin(user) {
		return control.ImageMergeView{}, fail(m, CodeDenied, "")
	}
	b := c.f.w.imageMerge
	b.On = slices.Clone(b.On)
	return control.ImageMergeView{Schema: 1, Book: b}, nil
}

// applyImageMerge models the set-image-merge reducer: a known server, the
// book's revision, and a real change (the same value is ConditionFailed).
func (c *fakeConn) applyImageMerge(op UserOperation, actor string) error {
	w := c.f.w
	if !w.admin(actor) {
		return errForbidden
	}
	var ch control.ImageMergeChange
	if decodePayload(op.Change.Payload, &ch) != nil || ch.Node == "" {
		return errors.New("payload")
	}
	if op.Change.Expected != w.imageMerge.Revision {
		return errCAS
	}
	i, on := slices.BinarySearch(w.imageMerge.On, ch.Node)
	if on == ch.Enabled {
		return errCAS
	}
	next := slices.Clone(w.imageMerge.On)
	if ch.Enabled {
		if !slices.ContainsFunc(w.members, func(m FixtureMember) bool { return m.ID == ch.Node }) {
			return errCAS
		}
		next = slices.Insert(next, i, ch.Node)
	} else {
		next = slices.Delete(next, i, i+1)
	}
	if len(next) == 0 {
		next = nil
	}
	w.imageMerge = control.ImageMerge{Revision: w.imageMerge.Revision + 1, On: next}
	return nil
}
