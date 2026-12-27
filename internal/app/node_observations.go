// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type observedContainerCPU struct {
	At  time.Time
	CPU container.CPUStats
}

// Edge measurements stay in observations.db, outside the management FSM.
// They may diagnose a node, never authorize a container or reserve capacity.
func (r *Runtime) storeNodeObservation(caller sfcp.Identity, raw []byte) error {
	report, err := observability.Decode(raw)
	if err != nil || report.Key != [32]byte(caller) || report.Cluster != r.controlPolicy.Cluster {
		return sfcp.ErrAdmission
	}
	v, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return err
	}
	p, err := r.controlPolicy.Current(v.State)
	if err != nil {
		return err
	}
	d, err := p.Members(v.State)
	if err != nil {
		return err
	}
	entry, ok := d.Entry(report.Node)
	key, keyErr := identity.ParseKey(entry.CurrentPeer().Key)
	now := uint64(time.Now().UnixMilli())
	if !ok || keyErr != nil || key != report.Key || !d.MemberKey(report.Key) || report.Index > v.State.Index() || !observability.Fresh(report.At, now) {
		logsub.Infof(logsub.Members, "node observation dropped: node=%s source=%s reason=admission member=%t index=%d local-index=%d at=%d now=%d", report.Node, report.Source(), ok && keyErr == nil && key == report.Key && d.MemberKey(report.Key), report.Index, v.State.Index(), report.At, now)
		return sfcp.ErrAdmission
	}
	r.reportMu.Lock()
	defer r.reportMu.Unlock()
	return r.storeValidatedNodeObservation(report, raw)
}

// Caller holds reportMu; report/caller membership/freshness were checked above,
// or the local actual-pull publisher constructed them from the current view.
func (r *Runtime) storeValidatedNodeObservation(report observability.Report, raw []byte) error {
	id := "node-observation/" + report.Node + "/" + report.Source()
	var prior *observability.Report
	if old, e := r.reports.Get(id); e == nil {
		previous, e := observability.Decode(old)
		if e != nil {
			return e
		}
		prior = &previous
		if bytes.Equal(old, raw) {
			return nil
		}
		newPull := previous.RegistryPull != nil && report.RegistryPull != nil && previous.RegistryPull.Sequence < report.RegistryPull.Sequence
		stale := func(reason string) error {
			logsub.Infof(logsub.Members, "node observation dropped: node=%s source=%s reason=%s at=%d stored-at=%d index=%d stored-index=%d", report.Node, report.Source(), reason, report.At, previous.At, report.Index, previous.Index)
			return nil
		}
		if previous.Key == report.Key && !newPull && (previous.At >= report.At || report.RegistryPull == nil && previous.Index > report.Index) {
			return stale("older-than-stored")
		} // no stale overwrite
		if previous.Key == report.Key && previous.RegistryPull != nil && report.RegistryPull != nil &&
			(previous.RegistryPull.Sequence > report.RegistryPull.Sequence || previous.RegistryPull.Sequence == report.RegistryPull.Sequence && *previous.RegistryPull != *report.RegistryPull) {
			return stale("older-registry-pull") // an old republished sample cannot replace a new pull
		}
		if previous.Key == report.Key && previous.DNSUpstream != nil && report.DNSUpstream != nil && previous.DNSUpstream.Sequence > report.DNSUpstream.Sequence {
			return stale("older-dns-upstream") // a republished old notice cannot replace a newer one
		}
		if previous.Volume != nil && report.Volume != nil && previous.Volume.Binding == report.Volume.Binding && previous.Volume.ScannedAt > report.Volume.ScannedAt {
			return stale("older-volume-scan") // an older scan cannot replace a newer one of the same volume
		}
		if previous.Task != nil && report.Task != nil && (previous.Task.Generation > report.Task.Generation || previous.Task.Generation == report.Task.Generation && previous.Task.Revision > report.Task.Revision) {
			return stale("older-task-revision")
		}
	} else if !errors.Is(e, storage.ErrMissing) {
		return e
	}
	if err := r.appendObservationEvents(prior, report); err != nil {
		return err
	}
	if err := r.reports.Write(map[string][]byte{id: raw}); err != nil {
		return err
	}
	now := time.Now()
	due := r.observationEventDue(id, report, now)
	if due {
		// Two notices: a structural change tells every reader; the measured
		// numbers (which change nearly every round) tell only the screens
		// that show them (Jay: measured values update only while visible).
		// The structural notice carries the structure digest and is sent
		// again every observationResend, so one that was lost is made up
		// at the next round; a reader that already saw the digest skips it.
		if digest, send := r.observationStructureDue(id, report, now); send {
			r.publishNodeObservation(report, eventbus.KindNodeObservation, digest)
		}
		if observationHasMeasured(report) {
			r.publishNodeObservation(report, eventbus.KindNodeMeasured, "")
		}
	}
	r.noteImageAnswers(prior, report)
	if o := r.obsTopics; o != nil && report.Node == o.self {
		o.published(report, raw, due)
	}
	return nil
}

// observationEventDue reports whether storing report under id should tell event
// subscribers (the web's live view): when the report's content changed, or
// when the last event for it is observationResend old, so a reader still
// sees a fresh observedAt before the report would turn stale. A report that
// only carries a new time, index and signature is otherwise stored silently:
// every node re-sends every report each round, and an event per report made
// a burst of events each round. Caller holds reportMu.
func (r *Runtime) observationEventDue(id string, report observability.Report, now time.Time) bool {
	digest := observationContent(report)
	if r.observationPublished == nil {
		r.observationPublished = map[string]observationSentAt{}
	}
	last, seen := r.observationPublished[id]
	if seen && last.digest == digest && now.Sub(last.at) < observationResend {
		return false
	}
	r.observationPublished[id] = observationSentAt{digest: digest, at: now}
	return true
}

// publishNodeObservation tells event subscribers which observation changed.
// The tenant/app, when the observation belongs to one, decides who may read it.
func (r *Runtime) publishNodeObservation(report observability.Report, kind, note string) {
	e := eventbus.Event{Topic: eventbus.TopicReport, Kind: kind, Node: report.Node, Source: report.Source(), Note: note, Changed: true}
	switch {
	case report.Task != nil:
		e.Tenant, e.App = report.Task.Tenant, report.Task.App
	case report.Usage != nil:
		e.Tenant = report.Usage.Tenant
	case report.RegistryPull != nil:
		e.Tenant = report.RegistryPull.Tenant
	case report.DNSUpstream != nil:
		e.Tenant = report.DNSUpstream.Tenant
	}
	r.bus.Publish(e)
}

func (r *Runtime) nodeObservations(ctx context.Context, v cluster.View) ([]observability.Report, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	waiting := r.awaitObservations(ctx)
	reports, err := r.storedNodeObservations(ctx, v)
	return reports, waiting, err
}

// storedObservationsNow is storedNodeObservations for a query that must not
// wait. It also keeps the subscription, so the next read has newer rows.
func (r *Runtime) storedObservationsNow(ctx context.Context, v cluster.View) ([]observability.Report, error) {
	if o := r.obsTopics; o != nil {
		r.refreshObservationPeers(ctx)
		o.want(false)()
	}
	return r.storedNodeObservations(ctx, v)
}

// storedNodeObservations reads the stored reports of current members.
func (r *Runtime) storedNodeObservations(ctx context.Context, v cluster.View) ([]observability.Report, error) {
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return nil, err
	}
	rows, err := r.reports.Scan("node-observation/")
	if err != nil {
		return nil, err
	}
	out := make([]observability.Report, 0, len(rows))
	for path, raw := range rows {
		report, err := r.decodedObservations.decode(path, raw)
		if err != nil {
			return nil, err
		}
		entry, ok := d.Entry(report.Node)
		key, e := identity.ParseKey(entry.CurrentPeer().Key)
		if ok && e == nil && key == report.Key {
			out = append(out, report)
		}
	}
	r.decodedObservations.keep(rows)
	return out, ctx.Err()
}

// decodedObservations keeps the decoded form of each stored report while its
// stored bytes stay the same. Every node-list query read and decoded (and
// validated) all reports again (lab 2026-12-14 jay1: JSON decode and
// Report.Valid were a large part of the leader's idle CPU); most reports
// are unchanged between two queries. A hit needs identical bytes, so the
// result equals a fresh Decode. Callers only read the returned reports (the
// node views copy what they hand out).
type decodedObservations struct {
	mu   sync.Mutex
	byID map[string]decodedObservation
}

type decodedObservation struct {
	raw    []byte
	report observability.Report
}

func (d *decodedObservations) decode(path string, raw []byte) (observability.Report, error) {
	d.mu.Lock()
	if e, ok := d.byID[path]; ok && bytes.Equal(e.raw, raw) {
		d.mu.Unlock()
		return e.report, nil
	}
	d.mu.Unlock()
	report, err := observability.Decode(raw)
	if err != nil || path != "node-observation/"+report.Node+"/"+report.Source() {
		return observability.Report{}, observability.ErrReport
	}
	d.mu.Lock()
	if d.byID == nil {
		d.byID = map[string]decodedObservation{}
	}
	d.byID[path] = decodedObservation{raw: bytes.Clone(raw), report: report}
	d.mu.Unlock()
	return report, nil
}

// keep drops entries whose path is no longer stored.
func (d *decodedObservations) keep(rows map[string][]byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for path := range d.byID {
		if _, ok := rows[path]; !ok {
			delete(d.byID, path)
		}
	}
}

func (r *Runtime) collectNodeObservations(ctx context.Context, v cluster.View) ([][]byte, error) {
	r.observationMu.Lock()
	defer r.observationMu.Unlock()
	p, err := r.controlPolicy.Current(v.State)
	if err != nil {
		return nil, err
	}
	d, err := p.Members(v.State)
	if err != nil {
		return nil, err
	}
	entry, ok := d.Entry(r.Engine().ObservedNodeID())
	if v.State.Index() == 0 || !ok || !d.MemberKey(r.Identity.Public) {
		return nil, errObservationsNotReady
	}
	base := observability.Report{Kind: "node-observation", Schema: 1, Cluster: p.Cluster, Node: entry.Peer.ID, Key: r.Identity.Public, Index: v.State.Index()}
	out := [][]byte{}
	// An invalid sample is dropped on its own, with a log line; it never
	// keeps the node's other reports from being taken.
	appendReport := func(report observability.Report) error {
		report.At = uint64(time.Now().UnixMilli())
		report.Signature = ed25519.Sign(r.Identity.Private, observability.SigningBytes(report))
		if !report.Valid() {
			if c := report.Consensus; c != nil {
				logsub.Warnf(logsub.Members, "node observation dropped: node=%s source=consensus reason=invalid role=%q leader=%q term=%d applied=%d commit=%d last=%d snapshot-at=%d at=%d log-first=%d log-last=%d", report.Node, c.Role, c.Leader, c.Term, c.AppliedIndex, c.CommitIndex, c.LastIndex, c.SnapshotAt, report.At, c.LogFirstIndex, c.LogLastIndex)
				return nil
			}
			logsub.Warnf(logsub.Members, "node observation dropped: node=%s source=%s reason=invalid", report.Node, report.Source())
			return nil
		}
		raw, err := json.Marshal(report)
		if err == nil {
			out = append(out, raw)
		}
		return err
	}
	// The engine is asked once a round, within its own short limit: one that
	// never answers must not use up the round the other reports need.
	var engineInfo client.SystemInfoResult
	var engineErr error
	if r.docker != nil {
		ask, cancel := context.WithTimeout(ctx, engineInfoWait)
		engineInfo, engineErr = r.docker.Info(ask)
		cancel()
		r.noteEngineAnswer(base.Node, engineErr)
	}
	host, counter, hostErr := observability.ReadHost(r.observationCPU)
	host.Features = reportedFeatures(r.Engine().ClusterFeatures())
	host.RuntimeEnabled = r.docker != nil
	if keep := shortCPUWindow(hostErr, r.observationCPUAt, time.Now()); keep {
		host.CPUUsed, host.CPUSteal = r.observationCPUUsed, r.observationCPUSteal
	} else {
		r.observationCPU, r.observationCPUAt, r.observationCPUUsed, r.observationCPUSteal = counter, time.Now(), host.CPUUsed, host.CPUSteal
	}
	r.mu.RLock()
	host.ModuleReady = r.moduleError == nil
	if !host.ModuleReady {
		host.Unready = &observability.Unready{Reason: "MODULE_PASS_FAILED", Steps: failedSteps(r.moduleError), Causes: failureCauses(r.moduleError), Since: uint64(r.moduleErrorSince.UnixMilli())}
		if len(host.Unready.Steps) > 32 {
			host.Unready.Steps = host.Unready.Steps[:32]
		}
		var only bool
		host.Unready.Peers, only = waitedPeers(r.moduleError)
		if len(host.Unready.Peers) > 32 {
			host.Unready.Peers = host.Unready.Peers[:32]
		}
		if only {
			host.Unready.Reason = "PEER_WAIT"
		}
	}
	r.mu.RUnlock()
	// With the engine not answering, app steps fail because of the server.
	if u := host.Unready; u != nil && engineErr != nil && len(u.Steps) > 0 && len(u.Causes) > 0 {
		u.Causes = append([]observability.Cause{{Step: u.Steps[0], Code: codeEngineUnavailable}}, u.Causes[:min(len(u.Causes), observability.MaxCauses-1)]...)
	}
	if r.tunnel != nil {
		host.TunnelWaits = r.tunnel.Waits()
	}
	host.Build = r.buildCapability()
	if r.Engine().ClusterFeatures().Has(buildinfo.AppVolumeWaitV1) {
		host.VolumeWaits = r.volumeWaits(ctx)
	}
	if r.Engine().ClusterFeatures().Has(buildinfo.AppStartTriesV1) {
		host.StartTries = startTryReport(r.startTryRows(), r.startTimes())
	}
	r.webDaemonInReport(&host)
	if status, err := r.pauseStatus(); err == nil {
		host.Pause = pauseProgress(r.Engine().ClusterFeatures().Has(buildinfo.AppPauseWaitV1), status)
	}
	progress := r.reportsProgress()
	host.Fetches = r.imageWaves.reports(progress)
	if progress {
		host.Pulls = r.imageWaves.stepPulls(time.Now())
	}
	if r.workload != nil {
		host.RootTenants = slices.Clone(r.rootPolicy.Root)
	}
	host.ForwardBlocks = r.forwardBlocks.read(ctx)
	if r.Mesh != nil {
		host.Transit = r.Mesh.TransitSummary()
	}
	if r.installation != nil {
		host.ClusterApps = clusterAppReports(ctx, r.installation.config.ClusterApps.Enabled(), r.clusterAppRelease, r.clusterAppLiveState)
	}
	if hostErr != nil && host.CPUCapacity == 0 {
		host.ModuleReady = false
		if host.Unready == nil {
			host.Unready = &observability.Unready{Reason: "HOST_READ_FAILED"}
		}
	}
	h := base
	h.Host = &host
	if err := appendReport(h); err != nil {
		return nil, err
	}
	// Root and Docker data-root are the only nonregistered filesystem paths.
	paths := map[string]string{"system": "/"}
	if engineErr == nil && engineInfo.Info.DockerRootDir != "" {
		paths["container-runtime"] = engineInfo.Info.DockerRootDir
	}
	for source, path := range paths {
		disk, e := observability.InspectDisk(ctx, base.Node, path)
		if e != nil {
			continue
		} // old successful sample stays stale; never publish zeros
		disk.Source = source
		sample := base
		sample.Disk = &disk
		if err := appendReport(sample); err != nil {
			return nil, err
		}
	}
	// The block device inventory is one report; a busy or failed read
	// keeps the last stored inventory, which goes stale on its own.
	if devices, e := observability.InspectDevices(ctx); e != nil {
		logsub.Warnf(logsub.Members, "node observation dropped: node=%s source=devices reason=unavailable error=%v", base.Node, e)
	} else {
		devices.Recorded = r.recordedMounts(devices)
		if r.nodeDisks != nil {
			devices.Bundles = r.nodeDisks.bundleStates(ctx, devices)
		}
		sample := base
		sample.Devices = &devices
		if err := appendReport(sample); err != nil {
			return nil, err
		}
	}
	roots, err := p.NodeStorage(v.State)
	if err != nil {
		return nil, err
	}
	for _, root := range roots.Roots() {
		if root.Definition.Key != r.Identity.Public || root.Attestation == nil || root.Closed != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// The existing RootManager checks the registered directory identity.
		if r.nodeRoots == nil {
			continue
		}
		if _, e := r.nodeRoots.Space(ctx, root); e != nil {
			continue
		}
		disk, e := observability.InspectDisk(ctx, base.Node, rootPathOnNode(root.Definition.Path))
		if e != nil {
			continue
		}
		disk.Source, disk.RootID = "root/"+root.Definition.ID, root.Definition.ID
		disk.RootGeneration, disk.RootRevision = root.Generation, root.Revision
		sample := base
		sample.Disk = &disk
		if err := appendReport(sample); err != nil {
			return nil, err
		}
	}
	for _, peerEntry := range d.Entries {
		if peerEntry.Peer.ID == base.Node || !membership.FullMember(peerEntry) {
			continue
		}
		key, e := identity.ParseKey(peerEntry.CurrentPeer().Key)
		if e != nil {
			return nil, e
		}
		peer, known := r.Mesh.Peer(sfcp.Identity(key))
		if !known {
			continue
		}
		if link, known := r.Mesh.LinkObservation(base.Node, peer); known {
			sample := base
			sample.Link = &link
			if err := appendReport(sample); err != nil {
				return nil, err
			}
		}
	}
	if consensus, e := r.Engine().ConsensusObservation(ctx); e != nil {
		logsub.Warnf(logsub.Members, "node observation dropped: node=%s source=consensus reason=unavailable error=%v", base.Node, e)
	} else {
		if !entry.Peer.Voter && consensus.Role == "follower" {
			consensus.Role = "non-voter"
		}
		sample := base
		sample.Consensus = &consensus
		if err := appendReport(sample); err != nil {
			return nil, err
		}
	}
	usage, err := r.collectTenantUsage(ctx, v, base.Node, r.docker != nil && engineErr == nil)
	if err != nil {
		return out, err
	}
	for _, u := range usage {
		sample := base
		sample.Usage = &u
		if err := appendReport(sample); err != nil {
			return nil, err
		}
	}
	// Reuse the exact most recent owner inspection, without converting its
	// process state into lifecycle permission or synthesizing a fresh timestamp.
	stored, err := r.storedNodeObservations(ctx, v)
	if err != nil {
		return out, err
	}
	for _, report := range stored {
		if report.Node == base.Node && report.RegistryPull != nil {
			sample := base
			pull := *report.RegistryPull
			sample.RegistryPull = &pull
			if err := appendReport(sample); err != nil {
				return out, err
			}
			continue
		}
		if report.Node == base.Node && report.DNSUpstream != nil {
			// The notice itself is the change; a round only keeps it fresh.
			sample := base
			notice := *report.DNSUpstream
			sample.DNSUpstream = &notice
			if err := appendReport(sample); err != nil {
				return out, err
			}
			continue
		}
		if report.Node == base.Node && report.Task != nil && report.Index <= v.State.Index() && observability.Fresh(report.At, uint64(time.Now().UnixMilli())) {
			// The stored bytes as they are: encoding the report again would
			// drop fields this build does not know and break its signature.
			raw, err := r.reports.Get("node-observation/" + report.Node + "/" + report.Source())
			if errors.Is(err, storage.ErrMissing) {
				// Removed since the rows were listed.
				continue
			}
			if err != nil {
				return out, err
			}
			out = append(out, raw)
		}
	}
	for _, u := range r.volumeUsageSamples(ctx, v, p, base.Node, stored) {
		sample := base
		sample.Volume = &u
		if err := appendReport(sample); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (r *Runtime) publishTaskMeasurement(v cluster.View, app control.AppView, stage deployment.StageRecord, status workload.ContainerStatus) error {
	if status.TaskFact == nil || stage.Result == nil || stage.Command == nil {
		return nil
	}
	task := observability.Task{Tenant: app.Tenant, App: app.App, Deployment: app.Deployment, Key: stage.Command.Key, Native: status.NativeID, Generation: stage.Result.Generation, Revision: stage.Result.Revision, Fact: status.TaskFact.Clone(), StartedAt: status.StartedAt}
	if status.Exit != nil {
		code := int64(status.Exit.Code)
		task.ExitCode = &code
	}
	// The native facts belong to the exact original Task above. Publication
	// belongs to the current logical daemon: a retained native owner neither
	// authenticates with its old key nor publishes into its historical DB.
	publisher := r
	if r.parentRuntime != nil {
		publisher = r.parentRuntime
	}
	signer := publisher.commandIdentity()
	report := observability.Report{Kind: "node-observation", Schema: 1, Cluster: r.controlPolicy.Cluster, Node: publisher.Engine().ObservedNodeID(), Key: signer.Public, Index: v.State.Index(), At: uint64(time.Now().UnixMilli()), Task: &task}
	report.Signature = ed25519.Sign(signer.Private, observability.SigningBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return publisher.storeNodeObservation(sfcp.Identity(signer.Public), raw)
}

// observationResend is how long an unchanged report waits before it is
// published again. Receivers treat reports older than observability.MaxAge
// (120s) as stale, so an unchanged one must still arrive within that.
const observationResend = 60 * time.Second

type observationSentAt struct {
	digest [32]byte
	at     time.Time
}

// observationDigest identifies a report's content apart from when it was
// taken, the index it was taken at and its signature.
func observationDigest(raw []byte) (string, [32]byte, bool) {
	report, err := observability.Decode(raw)
	if err != nil {
		return "", [32]byte{}, false
	}
	return report.Source(), observationContent(report), true
}

// observationStructureDue says whether the structural notice for report is
// due, with the hex digest it carries: the structure changed, or the last
// notice for it is observationResend old. Caller holds reportMu.
func (r *Runtime) observationStructureDue(id string, report observability.Report, now time.Time) (string, bool) {
	d := observationStructure(report)
	if r.observationStructure == nil {
		r.observationStructure = map[string]observationSentAt{}
	}
	last, seen := r.observationStructure[id]
	if seen && last.digest == d && now.Sub(last.at) < observationResend {
		return "", false
	}
	r.observationStructure[id] = observationSentAt{digest: d, at: now}
	return hex.EncodeToString(d[:8]), true
}

// observationHasMeasured reports whether report carries numbers a node
// measures each round (the others, such as a task or a pull outcome, are
// structural by themselves).
func observationHasMeasured(report observability.Report) bool {
	return report.Host != nil || report.Disk != nil || report.Usage != nil || report.Link != nil || report.Consensus != nil || report.Volume != nil
}

// observationStructure is observationContent without the numbers a node
// measures each round (CPU, memory, disk use, link RTT and loss, consensus
// positions, volume scan results): they do not make a structural change.
func observationStructure(report observability.Report) [32]byte {
	if h := report.Host; h != nil {
		c := *h
		c.CPUUsed, c.CPUSteal, c.MemoryUsed = nil, nil, nil
		c.Fetches = answersOnly(c.Fetches)
		c.Pulls = slices.Clone(c.Pulls)
		for i := range c.Pulls {
			c.Pulls[i].Progress = observability.PullProgress{}
		}
		report.Host = &c
	}
	if d := report.Disk; d != nil {
		c := *d
		c.Used, c.Free, c.Available, c.InodesFree = 0, 0, 0, 0
		report.Disk = &c
	}
	if u := report.Usage; u != nil {
		c := *u
		c.CPUUsed, c.MemoryUsed = nil, nil
		report.Usage = &c
	}
	if l := report.Link; l != nil {
		c := *l
		c.RTTMillis, c.LossPct, c.Samples = nil, nil, 0
		report.Link = &c
	}
	if k := report.Consensus; k != nil {
		c := *k
		c.LastIndex, c.CommitIndex, c.AppliedIndex = 0, 0, 0
		c.SnapshotIndex, c.SnapshotBytes, c.SnapshotAt = 0, 0, 0
		c.LogFirstIndex, c.LogLastIndex, c.LogEntries, c.LogBytes = 0, 0, 0, 0
		report.Consensus = &c
	}
	if v := report.Volume; v != nil {
		c := *v
		c.Entries, c.Files, c.Directories, c.LogicalBytes, c.AllocatedBytes, c.ScannedAt = 0, 0, 0, 0, 0, 0
		report.Volume = &c
	}
	return observationContent(report)
}

// observationContent is a report's digest apart from when it was taken,
// the index it was taken at and its signature.
func observationContent(report observability.Report) [32]byte {
	report.At, report.Index, report.Signature = 0, 0, nil
	return sha256.Sum256(observability.SigningBytes(report))
}

// errObservationsNotReady: this node's committed view does not list it as a
// member yet (just after a join, before the entry is applied here), so it has
// nothing it may report. The loop says so once, not every round.
var errObservationsNotReady = errors.New("this node is not a member in its committed view yet")

// minCPUWindow is the shortest stretch a host CPU sample averages over.
const minCPUWindow = 10 * time.Second

// shortCPUWindow reports whether this round's CPU sample would cover less
// than minCPUWindow since the kept one. A round run soon after the last (a
// reader asked for fresh values) would then average mostly this round's own
// work, so the round reports the kept value and keeps its counter.
func shortCPUWindow(readErr error, kept, now time.Time) bool {
	return readErr == nil && !kept.IsZero() && now.Sub(kept) < minCPUWindow
}

// observationInterval is how often a node collects and sends its reports.
var observationInterval = 30 * time.Second

// observationWait is the wait before the next round: observationInterval
// give or take a tenth, so servers started together drift apart instead of
// all sending their reports to each other at the same moment.
func observationWait(interval time.Duration, random func(int64) int64) time.Duration {
	spread := int64(interval / 5)
	if spread <= 0 {
		return interval
	}
	return interval - interval/10 + time.Duration(random(spread))
}

func (r *Runtime) managedObservationLoop() {
	// The first round runs at once; the random waits after it spread the
	// servers' rounds apart.
	wait := time.NewTimer(0)
	defer wait.Stop()
	<-wait.C
	waiting := false
	for {
		ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		v, err := r.Engine().Read(ctx, false)
		var raw [][]byte
		if err == nil {
			raw, err = r.collectNodeObservations(ctx, v)
		}
		if notReady := errors.Is(err, errObservationsNotReady); notReady != waiting {
			waiting = notReady
			if notReady {
				logsub.Warnf(logsub.Members, "node observations waiting: %v", err)
			} else {
				logsub.Infof(logsub.Members, "node observations resumed")
			}
		}

		// One report that cannot be stored is dropped alone, with a log
		// line; the reports after it are still stored and published.
		for _, b := range raw {
			if writeErr := r.storeNodeObservation(sfcp.Identity(r.Identity.Public), b); writeErr != nil {
				source, _, _ := observationDigest(b)
				logsub.Warnf(logsub.Members, "node observation dropped: source=%s reason=local-store error=%v", source, writeErr)
				err = errors.Join(err, writeErr)
				continue
			}
		}
		r.refreshObservationPeers(ctx)
		if err != nil && !waiting {
			logsub.Warnf(logsub.Members, "node observation round incomplete: %v", err)
		}
		r.mu.Lock()
		r.reportError = err
		r.mu.Unlock()
		cancel()
		var kick <-chan struct{}
		interval := observationInterval
		if o := r.obsTopics; o != nil {
			o.finishRound()
			kick = o.kick
			if !o.wanted() {
				interval = observationIdleInterval
			} else if r.reportsProgress() && r.imageWaves.pulling() {
				// The numbers of a running pull are worth a shorter round
				// while somebody reads them.
				interval = min(interval, pullProgressEvery)
			}
		}
		wait.Reset(observationWait(interval, rand.Int63n))
		select {
		case <-r.ctx.Done():
			return
		case <-wait.C:
		case <-kick:
			if !wait.Stop() {
				<-wait.C
			}
		}
	}
}

// Container metrics reuse the existing Docker stats summarizer. Counts are
// authenticated owner inspections; inability to inspect is explicitly partial.
// noteEngineAnswer logs when the engine stops answering and when it answers
// again, not every round in between. r.observationMu is held.
func (r *Runtime) noteEngineAnswer(node string, err error) {
	switch silent := err != nil; {
	case silent && !r.engineSilent:
		logsub.Warnf(logsub.Members, "node observation waiting: node=%s container engine did not answer: %v", node, err)
		r.engineSilent = true
	case !silent && r.engineSilent:
		logsub.Warnf(logsub.Members, "node observation resumed: node=%s container engine answers", node)
		r.engineSilent = false
	}
}

// engineInfoWait bounds the engine question of one observation round.
const engineInfoWait = 3 * time.Second

// collectTenantUsage measures each tenant's containers; with no engine to
// ask, the rows say they are unmeasured.
func (r *Runtime) collectTenantUsage(ctx context.Context, v cluster.View, node string, engineAnswers bool) ([]observability.Usage, error) {
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return nil, err
	}
	usage := map[string]observability.Usage{}
	for _, limit := range resources.Quotas.Limits() {
		if limit.Node == node && limit.Tenant != "" {
			zeroCPU, zeroMemory := uint64(0), uint64(0)
			usage[limit.Tenant] = observability.Usage{Tenant: limit.Tenant, Complete: engineAnswers, CPUUsed: &zeroCPU, MemoryUsed: &zeroMemory}
		}
	}
	if !engineAnswers {
		out := []observability.Usage{}
		for _, u := range usage {
			u.CPUUsed, u.MemoryUsed = nil, nil
			out = append(out, u)
		}
		return out, nil
	}
	listed, err := r.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", "org.sfc.owner="+r.owner)})
	if err != nil {
		return nil, err
	}
	nextCPU := map[string]observedContainerCPU{}
	for _, item := range listed.Items {
		key := item.Labels["org.sfc.key"]
		parts := strings.Split(key, "/")
		if len(parts) != 5 || parts[0] != "workload" || parts[1] != "task" {
			continue
		}
		var goal deployment.GoalCommand
		object := v.State.Object(key)
		if !object.Present || json.Unmarshal([]byte(object.Value), &goal) != nil || goal.Node != node || goal.Tenant != parts[2] {
			if u, known := usage[parts[2]]; known {
				u.Complete = false
				usage[u.Tenant] = u
			}
			continue
		}
		u := usage[goal.Tenant]
		u.Tenant = goal.Tenant
		if r.workload == nil {
			u.Complete = false
			usage[u.Tenant] = u
			continue
		}
		native, running, e := r.workload.NativeIdentity(ctx, key)
		if e != nil || native != item.ID {
			u.Complete = false
			usage[u.Tenant] = u
			continue
		}
		u.Containers++
		actual, inspectErr := r.docker.ContainerInspect(ctx, item.ID)
		if inspectErr != nil || actual.Container.State == nil {
			u.Complete = false
			usage[u.Tenant] = u
			continue
		}
		unhealthy := actual.Container.State.Health != nil && string(actual.Container.State.Health.Status) == "unhealthy"
		if (!running && (goal.Lifecycle == nil || !goal.Lifecycle.Drain)) || actual.Container.State.Restarting || unhealthy {
			u.Problems++
		}
		if !running {
			if u.CPUUsed == nil && u.Containers == 1 {
				n := uint64(0)
				u.CPUUsed = &n
			}
			if u.MemoryUsed == nil && u.Containers == 1 {
				n := uint64(0)
				u.MemoryUsed = &n
			}
			usage[u.Tenant] = u
			continue
		}
		stats, e := r.docker.ContainerStats(ctx, item.ID, client.ContainerStatsOptions{})
		if e != nil {
			u.CPUUsed, u.MemoryUsed = nil, nil
			usage[u.Tenant] = u
			continue
		}
		var sample container.StatsResponse
		e = json.NewDecoder(io.LimitReader(stats.Body, 128<<10)).Decode(&sample)
		closeErr := stats.Body.Close()
		if e != nil || closeErr != nil {
			u.CPUUsed, u.MemoryUsed = nil, nil
			usage[u.Tenant] = u
			continue
		}
		if old, known := r.observationContainers[item.ID]; known && !sample.Read.IsZero() {
			sample.PreRead, sample.PreCPUStats = old.At, old.CPU
		}
		if !sample.Read.IsZero() && !sample.Read.After(time.Now()) {
			nextCPU[item.ID] = observedContainerCPU{At: sample.Read, CPU: sample.CPUStats}
		}
		summary := containerops.Summarize(sample)
		if summary.CPUPercent == nil || math.IsNaN(*summary.CPUPercent) || *summary.CPUPercent < 0 || *summary.CPUPercent > float64(math.MaxUint64)/1e7 {
			u.CPUUsed = nil
		} else {
			n := uint64(*summary.CPUPercent * 1e7)
			if u.Containers == 1 {
				u.CPUUsed = &n
			} else if u.CPUUsed != nil && n <= math.MaxUint64-*u.CPUUsed {
				total := *u.CPUUsed + n
				u.CPUUsed = &total
			} else {
				u.CPUUsed = nil
			}
		}
		memory := summary.MemoryWorkingSetBytes
		if memory == nil {
			memory = summary.MemoryBytes
		}
		if memory == nil {
			u.MemoryUsed = nil
		} else if u.Containers == 1 {
			n := *memory
			u.MemoryUsed = &n
		} else if u.MemoryUsed != nil && *memory <= math.MaxUint64-*u.MemoryUsed {
			n := *u.MemoryUsed + *memory
			u.MemoryUsed = &n
		} else {
			u.MemoryUsed = nil
		}
		usage[u.Tenant] = u
	}
	r.observationContainers = nextCPU
	keys := make([]string, 0, len(usage))
	for key := range usage {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]observability.Usage, 0, len(keys))
	for _, key := range keys {
		u := usage[key]
		if !u.Complete {
			u.CPUUsed, u.MemoryUsed = nil, nil
		}
		out = append(out, u)
	}
	return out, ctx.Err()
}

// buildCapability is what this server's Host observation says about image
// builds. Today's Docker engine always offers build containers, so only the
// workload module decides; a Seafield engine also reports its build API.
func (r *Runtime) buildCapability() *observability.Build {
	if r.imageBuild.native == nil {
		return &observability.Build{Reason: "WORKLOAD_OFF"}
	}
	return &observability.Build{Enabled: true}
}

// rootPathOnNode is a declared storage root's path on this node; one whose
// disk is not mounted keeps its declared text (the inspection then fails and
// the root is skipped, as for any root that cannot be read).
func rootPathOnNode(declared string) string {
	if p, err := nodestorage.ResolveRootPath(declared); err == nil {
		return p
	}
	return declared
}

// reportedFeatures is the feature list of this node's report. Builds up to
// 0.1.2.60 refuse a report that names more than buildinfo.MaxFirstFeatures, so
// buildinfo.Late is named only when every server has AppOneShotWaveV1, which
// those builds lack.
func reportedFeatures(cluster buildinfo.Features) []string {
	if cluster.Has(buildinfo.AppOneShotWaveV1) {
		return buildinfo.Own.Names()
	}
	return buildinfo.Own.Without(buildinfo.Late).Names()
}
