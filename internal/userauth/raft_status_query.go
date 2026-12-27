// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/raft"
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// RaftStatusMethod answers from the server it reaches, without going to the
// leader: it reports that server's own view of consensus.
var _ = defineLocal(define(api.RaftStatusMethod, true,
	func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RaftStatusQuery) (api.RaftStatus, string) {
		return s.raftStatus(ctx, view, session, q.After)
	}))

// LeaderRaftStatusMethod runs the same report on the leader; followers
// forward it there (service.go), so it always reads with quorum.
var _ = define(api.LeaderRaftStatusMethod, true,
	func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.RaftStatusQuery) (api.RaftStatus, string) {
		return s.raftStatus(ctx, view, session, q.After)
	})

func (c Client) RaftStatus(ctx context.Context, peer sfcp.Peer, session access.Session) (api.RaftStatus, error) {
	return c.RaftStatusPage(ctx, peer, session, "")
}

func (s Service) raftStatus(ctx context.Context, view cluster.View, session access.Session, after string) (api.RaftStatus, string) {
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	catalog, err := p.Catalog(view.State)
	if err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	if catalog.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), time.Now().Unix(), "", access.ManageCluster, "") != nil {
		return api.RaftStatus{}, "denied"
	}
	directory, err := p.Members(view.State)
	if err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	local, err := s.Engine.ConsensusObservation(ctx)
	if err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	now := uint64(time.Now().UnixMilli())
	status := api.RaftStatus{Leader: local.Leader, ObservedBy: s.Engine.ObservedNodeID(), Term: local.Term, CommitIndex: local.CommitIndex, AppliedIndex: local.AppliedIndex, ObservedAt: now, ContactMaxAge: s.Engine.ContactObservationMaxAge(), Stale: true, LocalLastAppliedAuthorization: true, Local: local, Nodes: []api.RaftNodeStatus{}}
	if writes, since := s.Engine.WriteCounts(); len(writes) != 0 {
		status.Writes, status.WritesSince = writes, uint64(since.UnixMilli())
	}
	installed, known := s.Engine.PublishedConfiguration()
	servers := map[string]raft.Server{}
	if known {
		status.ConfigurationIndex = installed.Index
		for _, server := range installed.Configuration.Servers {
			servers[string(server.ID)] = server
			if server.Suffrage == raft.Voter {
				status.Voters++
			}
		}
	}
	status.Quorum = status.Voters/2 + 1
	progress := map[string]cluster.ReplicationObservation{}
	for _, fact := range s.Engine.ReplicationObservations() {
		if fact.Term == local.Term {
			progress[fact.Node] = fact
		}
	}
	reports := []observability.Report{}
	var waiting []string
	if s.NodeObservations != nil {
		reports, waiting, err = s.NodeObservations(ctx, view)
		if err != nil {
			return api.RaftStatus{}, "unavailable"
		}
	}
	remote := map[string]observability.Report{}
	// The host fact (build version, features) is its own report, beside
	// the consensus one; take each node's latest of both.
	hosts := map[string]observability.Report{}
	for _, report := range reports {
		entry, known := directory.Entry(report.Node)
		key, keyErr := identity.ParseKey(entry.CurrentPeer().Key)
		if !known || keyErr != nil || key != report.Key {
			continue
		}
		if report.Consensus != nil && report.Cluster == p.Cluster && report.Valid() {
			if old, exists := remote[report.Node]; !exists || old.At < report.At {
				remote[report.Node] = report
			}
		}
		if report.Host != nil && report.Cluster == p.Cluster && report.Valid() {
			if old, exists := hosts[report.Node]; !exists || old.At < report.At {
				hosts[report.Node] = report
			}
		}
	}
	// A follower has direct evidence of two voters only: itself and the leader
	// whose heartbeat it accepted within the same contact limit the leader uses
	// for its ACKs. It never counts other followers from older reports.
	leaderContact := uint64(0)
	if local.Role == "follower" && local.Leader != "" {
		if at := s.Engine.LeaderContact(); at != 0 && at <= now && now-at <= status.ContactMaxAge {
			leaderContact = at
		}
	}
	for _, entry := range directory.Entries {
		row := api.RaftNodeStatus{Node: entry.Peer.ID, Role: "pending", Stale: true, Waiting: slices.Contains(waiting, entry.Peer.ID)}
		sameTerm := false
		server, installed := servers[row.Node]
		if phase, gone := directory.GonePhase(row.Node); gone && !installed {
			// A removed server keeps its member record only. It is not
			// waited for and its missing reports are not stale.
			row.Role, row.Stale, row.Waiting = string(phase), false, false
			status.Nodes = append(status.Nodes, row)
			continue
		}
		if installed {
			if server.Suffrage == raft.Voter {
				row.Role = "follower"
			} else {
				row.Role = "non-voter"
			}
		}
		if report, found := remote[row.Node]; found {
			fact := report.Consensus
			row.Term, row.ObservedAt = fact.Term, report.At
			sameTerm = fact.Term == local.Term
			row.Stale = !observability.Fresh(report.At, now) || !sameTerm
			applied := fact.AppliedIndex
			row.AppliedIndex = &applied
			if fact.SnapshotKnown {
				snapshot := fact.SnapshotIndex
				row.SnapshotIndex = &snapshot
			}
			if fact.LogKnown {
				entries := fact.LogEntries
				row.LogEntries = &entries
			}
			if fact.LogBytesKnown {
				bytes := fact.LogBytes
				row.LogBytes = &bytes
			}
			if installed && server.Suffrage == raft.Voter && fact.Role == "candidate" {
				row.Role = "candidate"
			}
		}
		if report, found := hosts[row.Node]; found {
			row.Version, row.Features = report.Host.Version, report.Host.Features
		}
		if row.Node == s.Engine.ObservedNodeID() {
			row.Term, row.ObservedAt, row.Stale = local.Term, now, false
			row.Version, row.Features = buildinfo.Version(), buildinfo.Own.Names()
			if installed {
				row.Role = local.Role
				if server.Suffrage != raft.Voter {
					row.Role = "non-voter"
				}
			}
			applied, snapshot, bytes, entries := local.AppliedIndex, local.SnapshotIndex, local.LogBytes, local.LogEntries
			row.AppliedIndex = &applied
			if local.SnapshotKnown {
				row.SnapshotIndex = &snapshot
			}
			if local.LogBytesKnown {
				row.LogBytes = &bytes
			}
			if local.LogKnown {
				row.LogEntries = &entries
			}
			if installed && server.Suffrage == raft.Voter && local.Role == "leader" {
				status.RespondingVoters++
			}
			if local.Role == "leader" {
				matched, lag := local.LastIndex, uint64(0)
				row.MatchIndex, row.Lag = &matched, &lag
				row.LastContact = now
			}
			if leaderContact != 0 {
				row.LastContact = leaderContact
				if installed && server.Suffrage == raft.Voter {
					status.RespondingVoters++
				}
			}
		} else if leaderContact != 0 && row.Node == local.Leader {
			row.LastContact = leaderContact
			if installed && server.Suffrage == raft.Voter {
				row.Role = "leader"
				status.RespondingVoters++
			}
		} else if local.Role == "leader" {
			if fact, found := progress[row.Node]; found {
				row.LastContact = fact.ContactAt
				fresh := fact.ContactAt <= now && now-fact.ContactAt <= status.ContactMaxAge
				if installed && server.Suffrage == raft.Voter && fresh {
					status.RespondingVoters++
				}
				if fact.MatchKnown {
					matched := fact.MatchIndex
					row.MatchIndex = &matched
					if matched <= local.LastIndex {
						lag := local.LastIndex - matched
						row.Lag = &lag
					}
				}
				row.Stale = leaderRowStale(fresh, sameTerm)
			}
		}
		status.Nodes = append(status.Nodes, row)
	}
	sameTerm := local.Term == s.Engine.CurrentObservedTerm()
	if local.Role == "leader" {
		status.QuorumHeld = status.RespondingVoters >= status.Quorum
	} else {
		status.QuorumHeld = leaderContact != 0
	}
	status.QuorumHeld = status.QuorumHeld && known && sameTerm
	status.Stale = !status.QuorumHeld
	status.Elections, status.ElectionEventsDropped = s.Engine.ElectionObservations()
	status.ObservationStorageError = s.Engine.ObservationStorageError()
	if status.Standby, err = p.StandbyPhase(view.State); err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	if noted, err := p.StandbyImportsOf(view.State); err != nil {
		return api.RaftStatus{}, "unavailable"
	} else if noted != (control.StandbyImports{}) {
		status.StandbyImports = &noted
	}
	status.Ledger, err = p.Storage(view.State)
	if err != nil {
		return api.RaftStatus{}, "unavailable"
	}
	slices.SortFunc(status.Nodes, func(a, b api.RaftNodeStatus) int { return strings.Compare(a.Node, b.Node) })
	basisRaw, _ := json.Marshal(struct {
		Term, Configuration, Catalog, Members uint64
		User                                  string
		Scopes                                []access.Scope
	}{status.Term, status.ConfigurationIndex, view.State.Object(control.CatalogKey).Revision, view.State.Object(control.MembersKey).Revision, session.User, session.Scopes})
	basis := sha256.Sum256(append([]byte("sfc-raft-status-page-1\x00"), basisRaw...))
	offset := uint32(0)
	if after != "" {
		raw, err := base64.RawURLEncoding.DecodeString(after)
		if err != nil || len(raw) != 37 || raw[0] != 1 || base64.RawURLEncoding.EncodeToString(raw) != after {
			return api.RaftStatus{}, "denied"
		}
		if [32]byte(raw[1:33]) != basis {
			return api.RaftStatus{}, "conflict"
		}
		offset = binary.LittleEndian.Uint32(raw[33:])
	}
	if uint64(offset) > uint64(len(status.Nodes)) {
		return api.RaftStatus{}, "denied"
	}
	end := min(int(offset)+32, len(status.Nodes))
	if end < len(status.Nodes) {
		raw := append([]byte{1}, basis[:]...)
		status.NodesNext = base64.RawURLEncoding.EncodeToString(binary.LittleEndian.AppendUint32(raw, uint32(end)))
	}
	status.Nodes = status.Nodes[int(offset):end]
	if jobs, err := p.Compactions(view.State); err == nil {
		status.LastManualCompact = control.LatestCompaction(jobs)
		for i := range status.Nodes {
			status.Nodes[i].LastManualCompact = lastNodeCompaction(jobs, status.Nodes[i].Node)
		}
	} else {
		return api.RaftStatus{}, "unavailable"
	}
	status.NodesRootRevision = view.State.Object(control.MembersKey).Revision
	return status, "ok"
}

func (c Client) RaftStatusPage(ctx context.Context, peer sfcp.Peer, session access.Session, after string) (api.RaftStatus, error) {
	return call(ctx, c, peer, session, api.RaftStatusMethod, api.RaftStatusQuery{After: after})
}

// LeaderRaftStatusPage asks peer, which forwards to the leader when it is
// a follower, for a page of the leader's raft-status.
func (c Client) LeaderRaftStatusPage(ctx context.Context, peer sfcp.Peer, session access.Session, after string) (api.RaftStatus, error) {
	return call(ctx, c, peer, session, api.LeaderRaftStatusMethod, api.RaftStatusQuery{After: after})
}

// leaderRowStale: on the leader, a follower row is stale only without live
// replication contact or without a report from this term. A node reports
// every 5 minutes while nobody watches it, longer than the report freshness
// limit, so the report's age alone would mark a healthy follower stale; the
// leader's contact is the stronger evidence, and APPLIED keeps its own age.
func leaderRowStale(contactFresh, reportThisTerm bool) bool {
	return !contactFresh || !reportThisTerm
}
