// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// ProjectEvents uses only committed inputs and immutable before/after state.
// It never reads wall time or produces a replacement management decision.
func (p Policy) ProjectEvents(before, after state.State, command state.Command, result state.Result) ([]eventlog.Event, error) {
	shellEvents, shellErr := p.NodeShellEvents(before, after, command, result)
	if shellErr != nil {
		return nil, shellErr
	}
	if result.Code != state.Applied || result.Index != after.Index() {
		return shellEvents, nil
	}
	var header struct {
		At                             uint64
		Tenant, App, Operation, Action string
	}
	var origin *UserOperation
	if strings.HasPrefix(command.Actor, "user/") {
		var op UserOperation
		if canonical([]byte(command.Value), &op) != nil || op.At <= 0 {
			return nil, nil
		}
		origin = &op
		header.At = uint64(op.At)
		header.Action = op.Change.Action
	} else if command.Kind == state.ModuleReport {
		if json.Unmarshal([]byte(command.Value), &header) != nil {
			return nil, nil
		}
	} else {
		return nil, nil
	}
	if header.At == 0 || header.At > ^uint64(0)/1000 {
		return nil, nil
	}
	at := header.At * 1000
	base := eventlog.Detail{Operation: header.Operation}
	if origin != nil {
		eventReason(&base, *origin)
		base.Operation = origin.RequestID
	}
	events := shellEvents
	emit := func(kind, scope string, target eventlog.Target, detail eventlog.Detail) {
		events = append(events, eventlog.Event{Kind: kind, Scope: scope, At: at, Target: target, Detail: detail})
	}
	if book, ok := bookFor(command.Key); ok && book.Events != nil {
		in := EventInput{Before: before, After: after, Command: command, Origin: origin, At: header.At, Action: header.Action, Tenant: header.Tenant, App: header.App, Base: base}
		if err := book.Events(p, in, emit); err != nil {
			return nil, err
		}
	}

	for _, e := range events {
		if !e.Valid() {
			return nil, eventlog.ErrInvalid
		}
	}
	return events, nil
}
func eventReason(detail *eventlog.Detail, op UserOperation) {
	detail.Actor = op.Session.User
	if op.Reason != nil {
		detail.Reason = op.Reason.Text
		detail.IncidentID = op.Reason.IncidentID
		detail.ApprovedBy = op.Reason.ApprovedBy
	}
}
func deliveryRevision(d *deployment.Delivery) uint64 {
	if d == nil {
		return 0
	}
	return d.Revision()
}
func deliveryCandidate(d *deployment.Delivery) (deployment.DeliverySelection, bool) {
	if d == nil {
		return deployment.DeliverySelection{}, false
	}
	return d.CandidateSelection()
}
func priorAppInput(entry appEntry, operation string) bool {
	var current *appVersion
	for i := range entry.Versions {
		if entry.Versions[i].Operation == operation {
			current = &entry.Versions[i]
			break
		}
	}
	if current == nil {
		return false
	}
	var immediatelyPrevious *appVersion
	for i := range entry.Versions {
		past := &entry.Versions[i]
		if past.Revision < current.Revision && (immediatelyPrevious == nil || past.Revision > immediatelyPrevious.Revision) {
			immediatelyPrevious = past
		}
	}
	if immediatelyPrevious == nil || immediatelyPrevious.Digest == current.Digest {
		return false
	}
	for _, past := range entry.Versions {
		if past.Revision < current.Revision && past.Digest == current.Digest && past.Status == "Succeeded" {
			return true
		}
	}
	return false
}

// EventAccess is evaluated on the current management view before any local
// cursor, filtering, page limit or source metadata is revealed.
func (p Policy) EventAccess(s state.State, session access.Session, at int64, q eventlog.Query) (func(eventlog.Record) bool, error) {
	p, err := p.Current(s)
	if err != nil || !q.Valid() {
		return nil, access.ErrDenied
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	action := access.Read
	if q.Tenant == "" {
		action = access.ManageCluster
	}
	if users.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, q.Tenant, action, "") != nil {
		return nil, access.ErrDenied
	}
	var nodes []string
	var since uint64 // Unix ms
	if q.Tenant != "" {
		since = uint64(p.earlierTenantSince(users, session, at, q.Tenant)) * 1000
		tenant, known := users.Tenant(q.Tenant)
		if !known {
			return nil, access.ErrDenied
		}
		nodes = tenant.AllowedNodes
		if q.Node != "" && !slices.Contains(nodes, q.Node) {
			return nil, access.ErrDenied
		}
	}
	members, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	return func(record eventlog.Record) bool {
		if !record.Valid() || record.Cluster != p.Cluster || !members.HistoricalMemberKey(record.SourceKey) {
			return false
		}
		if q.Tenant == "" {
			return true
		}
		if record.Event.Target.Tenant != q.Tenant || record.Event.At < since {
			return false
		}
		if node := record.Event.Target.Node; node != "" {
			return slices.Contains(nodes, node)
		}
		// Committed app/CD events can be projected by a control which does
		// not host this tenant's containers. Its source is a journal location,
		// not an extra tenant node/resource permission.
		return record.Event.Authority != "" || slices.Contains(nodes, record.SourceNode)
	}, nil
}
