// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// ImageMergeKey is the book of the servers that merge identical image blobs
// of their managed registries into their cluster image store
// (devel/design/cluster-images.md step 2). The system administrator turns
// it on and off per server. Off stops new merging only; blobs already merged
// stay where they are and keep being served.
//
// Until step 3 (filling merged blobs back before a registry Volume moves or
// is backed up) every server starts off; step 3 makes on the default.
const ImageMergeKey = "control/image-merge"

// ImageMergeAction turns merging on or off on one server: payload
// ImageMergeChange, Change.Expected the book's revision.
const ImageMergeAction = "set-image-merge"

const maxImageMergeNodes = 1024

type ImageMergeChange struct {
	Node    string
	Enabled bool
}

// ImageMerge is the book: the servers with merging on, sorted.
type ImageMerge struct {
	Revision uint64
	On       []string `json:",omitempty"`
}

// Enabled reports whether node merges.
func (m ImageMerge) Enabled(node string) bool {
	_, found := slices.BinarySearch(m.On, node)
	return found
}

type imageMergeCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	On       []string        `json:",omitempty"`
	Last     *ImageMergeLast `json:",omitempty"`
	// Adopted are the servers that came from an export.
	Adopted []settingProvenance `json:",omitempty"`
}

// ImageMergeLast is the last change, kept for its event.
type ImageMergeLast struct {
	Origin   UserOperation
	From, To uint64
}

func (p Policy) imageMerge(s state.State) (imageMergeCheckpoint, error) {
	raw, revision, err := readCheckpoint(s, ImageMergeKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return imageMergeCheckpoint{}, err
	}
	if raw == nil {
		return imageMergeCheckpoint{Schema: 1, Cluster: p.Cluster}, nil
	}
	var disk imageMergeCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || revision == 0 || len(disk.On) > maxImageMergeNodes {
		return imageMergeCheckpoint{}, ErrCatalog
	}
	for i, node := range disk.On {
		if !validID(node) || i > 0 && disk.On[i-1] >= node {
			return imageMergeCheckpoint{}, ErrCatalog
		}
	}
	if last := disk.Last; last != nil {
		var c ImageMergeChange
		adopted := last.Origin.Change.Action == AdoptImageMergeAction
		if last.To != revision || last.Origin.VerifyOriginal(p.Cluster) != nil || !adopted && (last.Origin.Change.Action != ImageMergeAction || last.Origin.Change.Expected != last.From || canonical(last.Origin.Change.Payload, &c) != nil) {
			return imageMergeCheckpoint{}, ErrCatalog
		}
	}
	return disk, nil
}

// ImageMerge is the book; revision 0 and every server off before its first
// change.
func (p Policy) ImageMerge(s state.State) (ImageMerge, error) {
	disk, err := p.imageMerge(s)
	if err != nil {
		return ImageMerge{}, err
	}
	return ImageMerge{Revision: disk.Revision, On: slices.Clone(disk.On)}, nil
}

// imageMergeEnabled is whether node merges; an unreadable book is off.
func (p Policy) imageMergeEnabled(s state.State, node string) bool {
	m, err := p.ImageMerge(s)
	return err == nil && m.Enabled(node)
}

func (p Policy) reduceImageMerge(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != ImageMergeKey {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || op.Change.Action != ImageMergeAction && op.Change.Action != AdoptImageMergeAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptImageMergeAction {
		disk, err := p.imageMerge(s)
		if err != nil || disk.Revision == ^uint64(0) {
			return nil, state.Invalid
		}
		from := disk.Revision
		if w, code := p.adoptImageMerge(s, &disk, op.Change); code != state.Applied {
			return w, code
		}
		return p.writeImageMerge(s, disk, op, from)
	}
	var c ImageMergeChange
	if canonical(op.Change.Payload, &c) != nil || !validID(c.Node) {
		return nil, state.Invalid
	}
	disk, err := p.imageMerge(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Expected != disk.Revision || disk.Revision == ^uint64(0) {
		return nil, state.ConditionFailed
	}
	i, on := slices.BinarySearch(disk.On, c.Node)
	if on == c.Enabled {
		return state.Refuse("the node is already in that state")
	}
	next := slices.Clone(disk.On)
	if c.Enabled {
		if _, err := p.nodeOwner(s, c.Node); err != nil {
			return state.Refuse("the node has no owner")
		}
		if len(next) >= maxImageMergeNodes {
			return nil, state.Invalid
		}
		next = slices.Insert(next, i, c.Node)
	} else {
		next = slices.Delete(next, i, i+1)
	}
	disk.On = next
	if !c.Enabled {
		disk.Adopted = slices.DeleteFunc(slices.Clone(disk.Adopted), func(r settingProvenance) bool { return r.Target == c.Node })
	}
	return p.writeImageMerge(s, disk, op, op.Change.Expected)
}

func (p Policy) writeImageMerge(s state.State, disk imageMergeCheckpoint, op UserOperation, from uint64) (map[string][]byte, state.Code) {
	disk.Revision++
	if len(disk.On) == 0 {
		disk.On = nil
	}
	if len(disk.Adopted) == 0 {
		disk.Adopted = nil
	}
	disk.Last = &ImageMergeLast{Origin: op, From: from, To: disk.Revision}
	raw, err := json.Marshal(disk)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, ImageMergeKey, p.Cluster, p.TrustRoot, disk.Revision, raw)
}

// authorizeImageMerge: the system administrator.
func authorizeImageMerge(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	if op.Change.Action == AdoptImageMergeAction {
		return authorizeSystemCluster(p, s, c, op)
	}
	var v ImageMergeChange
	if canonical(op.Change.Payload, &v) != nil || !validID(v.Node) {
		return access.ErrInvalid
	}
	return authorizeSystemCluster(p, s, c, op)
}

// ImageMergeQuery reads the book; it has no fields.
type ImageMergeQuery struct{}

// ImageMergeView is the book for a system administrator.
type ImageMergeView struct {
	Schema uint8
	Book   ImageMerge
}

func (v ImageMergeView) Valid() bool {
	if v.Schema != 1 || len(v.Book.On) > maxImageMergeNodes {
		return false
	}
	for i, node := range v.Book.On {
		if !validID(node) || i > 0 && v.Book.On[i-1] >= node {
			return false
		}
	}
	return true
}

// ReadImageMerge is the book for a system administrator.
func (p Policy) ReadImageMerge(s state.State, session access.Session, at int64) (ImageMergeView, error) {
	current, err := p.Current(s)
	if err != nil {
		return ImageMergeView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return ImageMergeView{}, err
	}
	if c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil || !c.SystemAllowed(session.User) {
		return ImageMergeView{}, access.ErrDenied
	}
	b, err := current.ImageMerge(s)
	if err != nil {
		return ImageMergeView{}, err
	}
	return ImageMergeView{Schema: 1, Book: b}, nil
}

func imageMergeEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, err := p.imageMerge(before)
	if err != nil {
		return err
	}
	next, err := p.imageMerge(after)
	if err != nil || next.Revision == old.Revision || next.Last == nil || next.Last.To != next.Revision {
		return err
	}
	// The server whose state differs, whichever command changed it.
	var c ImageMergeChange
	for _, node := range next.On {
		if !slices.Contains(old.On, node) {
			c = ImageMergeChange{Node: node, Enabled: true}
		}
	}
	for _, node := range old.On {
		if !slices.Contains(next.On, node) {
			c = ImageMergeChange{Node: node}
		}
	}
	if c.Node == "" {
		return nil
	}
	detail := eventlog.Detail{Operation: next.Last.Origin.RequestID, FromVersion: next.Last.From, ToVersion: next.Last.To}
	eventReason(&detail, next.Last.Origin)
	state := "off"
	if c.Enabled {
		state = "on"
	}
	detail.OperatorReason, detail.Reason = detail.Reason, "image merging "+state
	emit("image-merge-changed", "node", eventlog.Target{Node: c.Node}, detail)
	return nil
}

// imageMergeBook is the ImageMergeKey book (books.go).
var imageMergeBook = Book{
	Key:       ImageMergeKey,
	Actions:   []string{ImageMergeAction, AdoptImageMergeAction},
	Reduce:    Policy.reduceImageMerge,
	Authorize: authorizeImageMerge,
	Events:    rootEvents(imageMergeEvents),
}
