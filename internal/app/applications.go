// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/wait"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

var errNoAppLeader = errors.New("no current app leader")

// appLeaderWait bounds how long a request waits for a restarted follower to
// learn the leader. It is a few Raft heartbeat timeouts.
const appLeaderWait = 3 * time.Second

// awaitAppLeader returns once this node knows a leader, the wait bound
// passes, or ctx ends. The caller's request still decides the outcome.
func (r *Runtime) awaitAppLeader(ctx context.Context) {
	// A leader change wakes it (event-wait W-b); the limit is the old one.
	_ = wait.Until(ctx, r.waits, "app-leader", appLeaderWait, []wait.Source{wait.On(wait.Leader)}, func() (bool, error) {
		_, id := r.Engine().Leader()
		return id != "", nil
	})
}

var errAppLeaderPeerUnavailable = fmt.Errorf("current app leader peer unavailable: %w", sfcp.ErrAdmission)

func (r *Runtime) appCommand(method, caller string, input []byte, v cluster.View) (state.Command, error) {
	key, err := identity.ParseKey(caller)
	if err != nil || v.Local {
		return state.Command{}, sfcp.ErrAdmission
	}
	if method == "image-build-cache-automatic-report" {
		cmd, err := r.controlPolicy.ResolveImageBuildCacheAutomaticReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.ImageBuildCacheAutomaticReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "image-build-automatic-git-report" {
		cmd, err := r.controlPolicy.ResolveImageBuildAutomaticGitReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.ImageBuildAutomaticGitReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "image-build-git-observation-report" {
		cmd, err := r.controlPolicy.ResolveImageBuildGitObservationReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.ImageBuildGitObservationReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "image-build-cache-prune-report" {
		cmd, err := r.controlPolicy.ResolveImageBuildCachePruneReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.ImageBuildCachePruneReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "image-build-job-report" {
		cmd, err := r.controlPolicy.ResolveImageBuildJobReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.ImageBuildJobReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "image-build-owner-report" {
		report, err := schema.Decode[control.ImageBuildOwnerReport](input)
		now := time.Now().Unix()
		if err != nil || report.Part != nil && (!access.Recent(report.Part.At, now, 30)) {
			return state.Command{}, sfcp.ErrAdmission
		}
		return r.controlPolicy.ResolveImageBuildOwnerReport(v.State, key, input)
	}
	if method == "registry-maintenance-report" {
		command, err := r.controlPolicy.ResolveRegistryMaintenanceReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.RegistryMaintenanceReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "ingress-applied-report" {
		command, err := r.controlPolicy.ResolveIngressAppliedReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.IngressAppliedReport](input)
			if err != nil || !access.Recent(report.At, uint64(time.Now().Unix()), 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "image-cache-report" {
		command, err := r.controlPolicy.ResolveImageCacheReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.ImageCacheReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "tunnel-reconnect-report" {
		command, err := r.controlPolicy.ResolveTunnelReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.TunnelReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "ingress-routable-advance-report" {
		command, err := r.controlPolicy.ResolveIngressRoutableAdvanceReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.IngressRoutableAdvanceReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "ingress-tree-auto-report" {
		command, err := r.controlPolicy.ResolveIngressTreeAutoReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			report, err := schema.Decode[control.IngressTreeAutoReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "compact-report" {
		report, err := schema.Decode[control.CompactReport](input)
		if err != nil {
			return state.Command{}, err
		}
		_, leader := r.Engine().Leader()
		if report.Action == "begin" || report.Action == "skip" {
			if report.Leader != string(leader) {
				return state.Command{}, sfcp.ErrAdmission
			}
		}
		command, err := r.controlPolicy.ResolveCompactReport(v.State, key, input)
		if err != nil {
			return command, err
		}
		if _, found := v.State.LookupResult(command); !found {
			now := uint64(time.Now().Unix())
			if !access.Recent(report.At, now, 30) {
				return command, sfcp.ErrAdmission
			}
		}
		return command, nil
	}
	if method == "credential-store-report" {
		cmd, err := r.controlPolicy.ResolveCredentialStoreReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, e := schema.Decode[control.CredentialStoreReport](input)
			now := uint64(time.Now().Unix())
			if e != nil || !access.Recent(report.At, now, 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "vault-holder-report" {
		cmd, err := r.controlPolicy.ResolveVaultHolderReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, e := schema.Decode[control.VaultHolderReport](input)
			now := uint64(time.Now().Unix())
			if e != nil || !access.Recent(report.At, now, 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "vps-report" {
		cmd, err := r.controlPolicy.ResolveVPSReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, e := schema.Decode[control.VPSReport](input)
			now := uint64(time.Now().Unix())
			if e != nil || !access.Recent(report.At, now, 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "owned-vps-report" {
		cmd, err := r.controlPolicy.ResolveOwnedVPSReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, e := schema.Decode[control.OwnedVPSReport](input)
			now := uint64(time.Now().Unix())
			if e != nil || !access.Recent(report.At, now, 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "certificate-expiry-report" {
		cmd, err := r.controlPolicy.ResolveCertificateExpiry(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, e := schema.Decode[control.CertificateExpiryReport](input)
			now := uint64(time.Now().Unix())
			if e != nil || !access.Recent(report.At, now, 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "standalone-policy-report" {
		cmd, err := r.controlPolicy.ResolveAppCommand(v.State, method, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			q, err := schema.Decode[control.StandalonePolicyReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(q.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "app-task-policy-report" {
		cmd, err := r.controlPolicy.ResolveAppCommand(v.State, method, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			q, err := schema.Decode[control.AppTaskPolicyReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(q.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "task-restart-report" {
		cmd, err := r.controlPolicy.ResolveAppCommand(v.State, method, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.TaskRestartReport](input)
			now := uint64(time.Now().Unix())
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "app-delivery-progress" {
		cmd, err := r.controlPolicy.ResolveAppCommand(v.State, method, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, decodeErr := schema.Decode[control.AppDeliveryProgress](input)
			now := time.Now().Unix()
			if decodeErr != nil || !access.Fresh(report.At, uint64(now), 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "node-hardware-report" {
		return r.controlPolicy.ResolveNodeHardwareReport(v.State, key, input)
	}
	if method == "node-shell-report" {
		return r.controlPolicy.ResolveNodeShellReport(v.State, key, input)
	}
	if method == "member-report" {
		cmd, err := r.controlPolicy.ResolveMemberReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if report, decodeErr := schema.Decode[control.MemberReport](input); decodeErr == nil && report.Action == "recovered" && report.Configuration != nil {
			if _, found := v.State.LookupResult(cmd); !found {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err = r.recoveredMatchesRaft(ctx, *report.Configuration); err != nil {
					return cmd, sfcp.ErrAdmission
				}
			}
		}
		return cmd, nil
	}
	if method == "tenant-retirement-report" {
		return r.controlPolicy.ResolveTenantRetirementReport(v.State, key, input)
	}
	if method == "recovery-report" {
		cmd, err := r.controlPolicy.ResolveRecoveryReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			// The FSM compares only proposal times; the leader admits a
			// report whose time is near its own clock (2-minute rule).
			report, e := schema.Decode[control.RecoveryReport](input)
			if e != nil || report.At < 0 || !access.Recent(report.At, time.Now().Unix(), 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == control.CompatRefreshMethod {
		cmd, err := r.controlPolicy.ResolveCompatRefreshReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			// The FSM reads no clock; the leader admits a report whose
			// time is near its own (the new refresh's lifetime starts then).
			report, e := schema.Decode[control.CompatRefreshReport](input)
			if e != nil || !access.Recent(report.At, time.Now().Unix(), 60) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "virtual-bridge-closed" {
		return r.controlPolicy.ResolveBridgeClosedReport(v.State, key, input)
	}
	if method == "network-leave-report" {
		return r.controlPolicy.ResolveNetworkLeaveReport(v.State, key, input)
	}
	if method == "system-network-report" {
		return r.controlPolicy.ResolveSystemNetworkReport(v.State, key, input)
	}
	if method == "node-storage-report" {
		return r.controlPolicy.ResolveNodeStorageReport(v.State, key, input)
	}
	if method == "external-registry-closed" {
		cmd, err := r.controlPolicy.ResolveExternalRegistryClose(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			q, err := schema.Decode[control.ExternalRegistryReaderClosed](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(q.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "registry-report" {
		cmd, err := r.controlPolicy.ResolveRegistryReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.RegistryReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 30) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-file-report" {
		return r.controlPolicy.ResolveVolumeFileReport(v.State, key, input)
	}
	if method == "volume-images-report" {
		cmd, err := r.controlPolicy.ResolveVolumeImagesReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeImagesReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-create-report" {
		cmd, err := r.controlPolicy.ResolveVolumeCreateReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeCreateReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-delete-report" {
		cmd, err := r.controlPolicy.ResolveVolumeDeleteReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeDeleteReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-remote-fence-report" {
		cmd, err := r.controlPolicy.ResolveVolumeRemoteFenceReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeRemoteFenceReport](input)
			if err != nil || !access.Recent(report.At, time.Now().Unix(), 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-archive-report" {
		cmd, err := r.controlPolicy.ResolveVolumeArchiveReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeArchiveReport](input)
			if err != nil || !access.Recent(report.At, time.Now().Unix(), 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-archive-key-report" {
		return r.controlPolicy.ResolveVolumeArchiveKeyReport(v.State, key, input)
	}
	if method == "volume-backup-report" {
		cmd, err := r.controlPolicy.ResolveVolumeBackupReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeBackupReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-move-report" {
		cmd, err := r.controlPolicy.ResolveVolumeMoveReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeMoveReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "volume-restore-report" {
		cmd, err := r.controlPolicy.ResolveVolumeRestoreReport(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VolumeRestoreReport](input)
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	if method == "vault-approve-command" {
		cmd, err := r.controlPolicy.ResolveVaultApprovalCommand(v.State, key, input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			report, err := schema.Decode[control.VaultApprovalReport]([]byte(cmd.Value))
			now := time.Now().Unix()
			if err != nil || !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
		return cmd, nil
	}
	cmd, err := r.controlPolicy.ResolveAppCommand(v.State, method, key, input)
	if err != nil {
		return cmd, err
	}
	if method == "network-dns-progress" {
		report, err := schema.Decode[control.NetworkDNSProgress](input)
		if err != nil {
			return cmd, err
		}
		if report.Close != nil {
			if _, found := v.State.LookupResult(cmd); !found {
				now := uint64(time.Now().Unix())
				if !access.Recent(report.At, now, 300) {
					return cmd, sfcp.ErrAdmission
				}
			}
		}
	}
	if method == "app-progress" {
		report, err := schema.Decode[control.AppProgress](input)
		if err != nil {
			return cmd, err
		}
		if _, found := v.State.LookupResult(cmd); !found {
			now := uint64(time.Now().Unix())
			if !access.Recent(report.At, now, 300) {
				return cmd, sfcp.ErrAdmission
			}
		}
	}
	return cmd, nil
}
func (r *Runtime) appCall(ctx context.Context, method string, input []byte) (cluster.ManagementReply, error) {
	reply, err := r.appCallLeader(ctx, method, input)
	return reply, callFailure(err)
}

func (r *Runtime) appCallLeader(ctx context.Context, method string, input []byte) (cluster.ManagementReply, error) {
	if r.Engine().IsLeader() {
		v, err := r.Engine().Read(ctx, true)
		if err != nil {
			return cluster.ManagementReply{}, err
		}
		reply := cluster.ManagementReply{Schema: 1, Code: "ok", Node: r.installation.record.Root.Self.ID, RaftIndex: v.RaftIndex, AppliedTerm: v.Term, CommandIndex: v.State.Index()}
		if _, report := cluster.ReportMethod(method); report {
			cmd, err := r.appCommand(method, r.commandIdentity().Actor(), input, v)
			if err != nil {
				return reply, deniedCommand{err}
			}
			committed, err := r.Engine().Submit(ctx, cmd)
			if err != nil {
				return reply, err
			}
			reply.Committed = &committed
			reply.RaftIndex, reply.AppliedTerm, reply.CommandIndex = committed.RaftIndex, committed.Term, committed.Result.Index
			return reply, nil
		}
		reply.Data, err = r.readModule(ctx, method, r.commandIdentity().Actor(), input, v)
		return reply, err
	}
	peer, err := r.leaderPeer(ctx)
	if err != nil {
		return cluster.ManagementReply{}, err
	}
	return cluster.CallManagement(ctx, r.Mesh, r.commandIdentity(), r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: method, Latest: true, Input: input})
}

// leaderPeer is the current leader's authenticated member transport peer.
func (r *Runtime) leaderPeer(ctx context.Context) (sfcp.Peer, error) {
	_, id := r.Engine().Leader()
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return sfcp.Peer{}, err
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return sfcp.Peer{}, err
	}
	entry, ok := members.Entry(string(id))
	if !ok {
		return sfcp.Peer{}, errNoAppLeader
	}
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if err != nil {
		return sfcp.Peer{}, err
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(key))
	if !ok || !peer.Member {
		// A known leader without a current authenticated transport is not a
		// source-policy revocation. Keep admission failure identity for callers.
		return sfcp.Peer{}, errAppLeaderPeerUnavailable
	}
	return peer, nil
}
func (r *Runtime) appProgress(ctx context.Context, v cluster.View, app control.AppView, action, key string, observation *deployment.Observation) error {
	return r.sendAppProgress(ctx, r.newAppProgress(v, app, action, key, observation))
}
func (r *Runtime) newAppProgress(v cluster.View, app control.AppView, action, key string, observation *deployment.Observation) control.AppProgress {
	report := control.AppProgress{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Tenant: app.Tenant, App: app.App, Operation: app.Operation.ID, Key: key, Action: action, Expected: app.Revision, At: uint64(time.Now().Unix()), Observation: observation, Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.AppsKey).Revision}
	if control.StageReport(action) {
		report.Stage = r.controlPolicy.StageDigest(v.State, app.Tenant, app.App, key)
		// A Task the current deploy removes has no stage; the app revision
		// decides its release once every server knows the report.
		report.RemovedTask = action == "release-inputs" && report.Stage == "" && r.Engine().ClusterFeatures().Has(buildinfo.AppDownRemovedV1)
	}
	return report
}
func (r *Runtime) sendAppProgress(ctx context.Context, report control.AppProgress) error {
	_, err := r.sendAppProgressAt(ctx, report)
	return err
}

// The positive original receipt supplies a command ordinal, never a guessed
// count or permission. Batches consume it before reading later dependencies.
func (r *Runtime) sendAppProgressAt(ctx context.Context, report control.AppProgress) (uint64, error) {
	if r.refuseProgress != nil {
		if err := r.refuseProgress(report); err != nil {
			return 0, err
		}
	}
	report.GatewayConsumers = r.Engine().ClusterFeatures().Has(buildinfo.AppGatewayConsumerV1)
	report.FollowedAbsent = r.Engine().ClusterFeatures().Has(buildinfo.AppFollowedAbsentV1)
	report.InputsCarry = r.Engine().ClusterFeatures().Has(buildinfo.AppInputsCarryV1)
	if o := report.Observation; report.Action == "observe" && o != nil && o.Restart != nil && o.Restart.User != nil && o.Restart.Control.Action == checker.StartContainer {
		report.TaskStart = r.Engine().ClusterFeatures().Has(buildinfo.AppTaskStartV1)
	}
	digest := sha256.Sum256(control.AppProgressBytes(report))
	report.RequestID = fmt.Sprintf("app/%x", digest)
	report.Signature = r.sign(control.AppProgressBytes(report))
	if report.Action == "observe" && report.Observation != nil {
		// An unchanged fact is renewed over SFCP, never written to Raft.
		if renewed, err := r.renewAppObservation(ctx, report); renewed || err != nil {
			return 0, err
		}
	}
	if report.Action == "bind-inputs" {
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return 0, err
		}
		if err = r.controlPolicy.CheckAppBinding(v.State, report); err != nil {
			return 0, fmt.Errorf("app binding awaits current reservation authority: %w", err)
		}
	}
	hold, holdable := appProgressHoldKey(report)
	if holdable && r.appReportRefused(hold, report, time.Now()) {
		return 0, fmt.Errorf("app progress %s held: the cluster refused this exact report and neither the app nor its book has changed: %w", report.Action, reconcile.ErrPending)
	}
	if holdable && r.reportHeld(hold, time.Now()) {
		return 0, fmt.Errorf("app progress %s held after a rejection: %w", report.Action, reconcile.ErrPending)
	}
	raw, _ := json.Marshal(report)
	reply, err := r.appCall(ctx, "app-progress", raw)
	if err != nil {
		return 0, err
	}
	if !holdable {
		// A report carrying an observation is a new owner fact; it must not
		// wait behind an earlier, different fact's rejection.
	} else if reply.Committed != nil && reply.Committed.Result.Code != state.Applied {
		// Each rejected report is a Raft entry and a ledger receipt: space
		// out the same report instead of resending it on every pass.
		r.holdReport(hold, moveReportRejected{report.Action, reply.Committed.Result.Code}, time.Now())
		r.noteAppReportRefused(hold, report, reply.Committed.Result.Code, time.Now())
	} else if reply.Committed != nil {
		r.holdReport(hold, nil, time.Now())
		r.appRefused.Delete(hold)
	}
	if reply.Committed == nil || reply.Committed.Result.Code != state.Applied || reply.Committed.Result.Index == 0 {
		err = fmt.Errorf("app progress %s rejected (key=%s app_revision=%d root_revision=%d): %s", report.Action, report.Key, report.Expected, report.RootRevision, committedText(reply.Committed))
		if report.Action == "finish" && reply.Committed != nil {
			if v, readErr := r.Engine().Read(ctx, false); readErr == nil {
				if why := r.explainAppFinish(v.State, report); why != "" {
					err = fmt.Errorf("%w: reason=%s", err, why)
				}
			}
		}
		if (report.Action == "prepare" || report.Action == "send") && reply.Committed != nil {
			if v, readErr := r.Engine().Read(ctx, false); readErr == nil {
				if why := r.controlPolicy.ExplainAppStageStep(v.State, report); why != "" {
					err = fmt.Errorf("%w: reason=%s", err, why)
				}
			}
		}
		if report.Action == "observe" && reply.Committed != nil {
			// Same as finish: replay the checks on the local view so a
			// repeating observe rejection names the failing check.
			if v, readErr := r.Engine().Read(ctx, false); readErr == nil {
				if why := r.controlPolicy.ExplainAppObserve(v.State, report); why != "" {
					err = fmt.Errorf("%w: reason=%s", err, why)
				}
			}
		}
		if reply.Committed != nil && reply.Committed.Result.Code != state.ConditionFailed && reply.Committed.Result.Reason == "" && report.Action != "finish" && report.Action != "prepare" && report.Action != "send" && report.Action != "observe" && report.Action != "retire-addresses" {
			// The result carries no reason (Invalid, Forbidden): replay the
			// reducer on the local view and name the check.
			if v, readErr := r.Engine().Read(ctx, false); readErr == nil {
				if cmd, cmdErr := report.Command(); cmdErr == nil {
					err = fmt.Errorf("%w: reason=%s", err, r.controlPolicy.ExplainAppReduce(v.State, cmd))
					// The reducer may apply while the module step refuses it
					// (size, patch, the managed validator) or the report ledger
					// is full: name that too.
					if module := r.explainModuleCommand(v.State, cmd); module != "" {
						err = fmt.Errorf("%w: module=%s", err, module)
					}
					if req, roots, known := v.State.ReportLedger(cmd.Actor, cmd.Key); req > 0 {
						err = fmt.Errorf("%w: ledger requests=%d roots=%d root_known=%t", err, req, roots, known)
					}
				}
			}
		}
		if report.Action == "retire-addresses" {
			// Result codes carry no reason; replay the reducer on the local
			// view so a repeating rejection names the failing condition.
			if v, readErr := r.Engine().Read(ctx, false); readErr == nil {
				if why := r.controlPolicy.ExplainAddressRetirement(v.State, report); why != "" {
					err = fmt.Errorf("%w: %s", err, why)
				}
			}
		}
		if reply.Committed == nil {
			return 0, unansweredCall{err}
		}
		return 0, reportRefusal(reply.Committed.Result.Code, err)
	}
	return reply.Committed.Result.Index, nil
}

// Collect durable command outcomes before native reconciliation. An adapter
// waiting for inputs must not prevent collecting the committed inputs result.
// This path only queries the original command and reports its existing result.
func (r *Runtime) collectAppResults(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	return r.collectAppResultsHolding(ctx, v, apps)
}

// collectAppResultsHolding reports one stored result to the leader. A failure
// that belongs to one app is returned as held, and the pass goes on to the
// next app; changed reports a sent report, or a failure that ends the pass.
func (r *Runtime) collectAppResultsHolding(ctx context.Context, v cluster.View, apps control.Apps) (changed bool, held error) {
	return r.eachApp(ctx, &r.appCollects, apps.Records(), func(app control.AppView) (bool, error) {
		return r.collectAppResult(ctx, v, apps, app)
	})
}

// collectAppResult reports the first stored result of app that this node owns.
func (r *Runtime) collectAppResult(ctx context.Context, v cluster.View, apps control.Apps, app control.AppView) (bool, error) {
	e, ok := apps.Execution(app.Tenant, app.App)
	if !ok || e.Status() == "Succeeded" || e.Status() == "Closed" {
		return false, nil
	}
	for _, step := range e.Steps() {
		metadata := step.Kind == "delivery" && step.Owner == ([32]byte{}) && step.Completion == deployment.Committed && r.Engine().IsLeader()
		if !metadata && step.Owner != r.Identity.Public {
			continue
		}
		stage, _ := e.Stage(step.Key)
		if stage.Command == nil && !e.ReplacementAllows(step.Key) {
			continue
		}
		if stage.Result != nil || stage.Command == nil || stage.Journal.Pending == nil || stage.Journal.Pending.Phase == reconcile.Prepared {
			continue
		}
		raw, err := state.EncodeCommand(*stage.Command)
		if err != nil {
			return false, err
		}
		reply, err := r.appCall(ctx, "app-result", raw)
		if err != nil {
			return false, err
		}
		result, err := schema.Decode[control.AppResult](reply.Data)
		if err != nil {
			return false, err
		}
		if result.Found && result.Result != nil {
			r.commandAnswered(*stage.Command, stepName(app, step.Key))
			r.noteStepResult(v.State, app, step, *stage.Command, *result.Result)
			err := r.appProgress(ctx, v, app, "collect", step.Key, nil)
			return err == nil, err
		}
	}
	return false, nil
}

// stepName names one app step in a log line.
func stepName(app control.AppView, key string) string {
	return "app " + app.Tenant + "/" + app.App + " " + key
}

// advanceApps sends a command once on the Prepared->Dispatched ACK. Later
// passes query its result and collect it; while there is none the command is
// recorded Unknown and sent again (app_command_again.go).
func (r *Runtime) advanceApps(ctx context.Context, v cluster.View, apps control.Apps) error {
	catalog, err := r.controlPolicy.Catalog(v.State)
	if err != nil {
		return err
	}
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	var waiting []waitingDeploy
	for _, app := range apps.Records() {
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok || e.Status() == "Succeeded" || e.Status() == "Closed" || !e.ImagesPending() {
			continue
		}
		inventory, _ := apps.Inventory(app.Tenant, app.App)
		if _, retiring := inventory.Retirement(); !retiring && r.Engine().IsLeader() {
			waiting = append(waiting, waitingDeploy{app, e})
		}
	}
	// Task steps wait (Execution.dependencies) until the leader records the
	// deploy's tag resolutions.
	r.resolveDeployImages(waiting)
	_, failed := r.eachApp(ctx, &r.appSteps, apps.Records(), func(app control.AppView) (bool, error) {
		return r.advanceApp(ctx, v, apps, catalog, resources, app)
	})
	return failed
}

// advanceApp takes the next step of app that this node owns. reported says
// that a report went to the leader, so the view is used up for this pass.
func (r *Runtime) advanceApp(ctx context.Context, v cluster.View, apps control.Apps, catalog access.Catalog, resources control.Resources, app control.AppView) (reported bool, err error) {
	report := func(action, key string) (bool, error) {
		err := r.appProgress(ctx, v, app, action, key, nil)
		return err == nil, err
	}
	e, ok := apps.Execution(app.Tenant, app.App)
	if !ok || e.Status() == "Succeeded" || e.Status() == "Closed" {
		return false, nil
	}
	inventory, _ := apps.Inventory(app.Tenant, app.App)
	_, retiring := inventory.Retirement()
	for _, step := range e.Steps() {
		metadata := step.Kind == "delivery" && step.Owner == ([32]byte{}) && step.Completion == deployment.Committed && r.Engine().IsLeader()
		// Delivery metadata belongs to the consensus leader, including a
		// control with no local native modules. Native steps still require
		// their original owner and installed adapters.
		if !metadata && step.Owner != r.Identity.Public {
			continue
		}
		wait := func(format string, args ...any) {
			r.noteAppWait(app, e.Revision(), step.Key, fmt.Sprintf(format, args...))
		}
		if !metadata && (r.network == nil || step.Kind != "bridge" && step.Kind != "network-ref" && (r.ingress == nil || step.Kind != "ingress") && (r.tunnel == nil || step.Kind != "tunnel") && (r.dnsPath == "" || step.Kind != "dns") && (r.workload == nil || step.Kind != "volume" && step.Kind != "task" && step.Kind != "inputs")) {
			wait("this server has no %s adapter", step.Kind)
			continue
		}
		stage, _ := e.Stage(step.Key)
		if retiring && (stage.Command == nil || stage.Journal.Pending == nil || stage.Journal.Pending.Phase == reconcile.Prepared) && !(stage.Command == nil && e.ReplacementAllows(step.Key)) {
			wait("the app is retiring")
			continue
		}
		if stage.Result != nil {
			r.noteAppWait(app, e.Revision(), step.Key, "")
			continue
		}
		// A paused server begins no step of a deploy that changes something
		// on it: it goes on after the pause.
		if !metadata && (stage.Command == nil || stage.Sendable()) && !stage.StoppingResend() {
			members, err := r.controlPolicy.Members(v.State)
			if err != nil {
				return false, err
			}
			if members.Pause(step.Node).Enabled && !e.NodeUntouched(step.Node, v.State.Object) {
				wait("%s", control.PausedReason(members, step.Node))
				continue
			}
		}
		if stage.Command == nil || stage.Sendable() {
			if status := e.Status(); status == "Paused" || status == "Failed" {
				wait("the deploy is %s", strings.ToLower(status))
				continue
			}
			// A resend while the app goes down is no new step of the plan.
			down := stage.StoppingResend() && e.Status() == "Stopping"
			if err := r.controlPolicy.CheckAcceptedAppStep(v.State, apps, catalog, app.Tenant, app.App, step.Key); err != nil && !down {
				wait("the accepted plan no longer admits this step: %v", err)
				continue
			}
		}
		if stage.Command == nil {
			if reason := control.NodeConnectionsRefusal(resources.Quotas, app.Tenant, step.Node); !metadata && reason != "" {
				wait("%s", reason)
				continue
			}
			if reason := control.TunnelQueueRefusal(resources.Quotas, app.Tenant, step.Node); step.Kind == "tunnel" && reason != "" {
				wait("%s", reason)
				continue
			}
			// The new generation needs an address slot that a generation
			// left behind still holds (releaseOrphanAddresses).
			if step.Kind == "task" {
				_, taken := e.AbandonedAside(step.Key)
				if held, found := blockingOrphan(apps.OrphanAddresses(v.State, app.Tenant, app.App), step.Key, taken, apps.AddressRoom); found {
					wait("the address %s of generation %d is not released yet", held.Address, held.Generation)
					continue
				}
			}
			if r.prepareHeld(e, step) {
				wait("prepare: held by a test")
				continue
			}
			if _, _, err = e.Prepare(catalog, e.Revision(), step.Key, v.State.Object(step.Key), uint64(time.Now().Unix())); err != nil {
				wait("prepare: %v%s", err, r.appDependencyWait(e, step.Key))
				continue
			}
			r.noteAppWait(app, e.Revision(), step.Key, "")
			return report("prepare", step.Key)
		}
		if stage.Journal.Pending == nil {
			continue
		}
		if stage.Sendable() {
			if _, _, err = e.Send(catalog, e.Revision(), step.Key, uint64(time.Now().Unix())); err != nil {
				wait("send: %v%s", err, r.appDependencyWait(e, step.Key))
				continue
			}
			if err = r.appProgress(ctx, v, app, "send", step.Key, nil); err != nil {
				return false, err
			}
			// The send is recorded: whatever happens to the command, the view
			// is used up.
			raw, err := state.EncodeCommand(*stage.Command)
			if err != nil {
				return true, err
			}
			reply, err := r.appCall(ctx, "app-command", raw)
			if err != nil {
				return true, err
			} // The original shared Dispatched state survives.
			if reply.Committed == nil {
				return true, errors.New("app command outcome unknown")
			}
			return true, nil
		}
		raw, err := state.EncodeCommand(*stage.Command)
		if err != nil {
			return false, err
		}
		reply, err := r.appCall(ctx, "app-result", raw)
		if err != nil {
			return false, err
		}
		result, err := schema.Decode[control.AppResult](reply.Data)
		if err != nil {
			return false, err
		}
		if result.Found && result.Result != nil {
			r.commandAnswered(*stage.Command, stepName(app, step.Key))
			r.noteStepResult(v.State, app, step, *stage.Command, *result.Result)
			return report("collect", step.Key)
		}
		if stage.Journal.Pending.Phase == reconcile.Dispatched {
			return report("unknown", step.Key)
		}
		if !e.Paused() {
			r.sendCommandAgain(ctx, v.State, *stage.Command, stepName(app, step.Key))
		}
	}
	if _, err := e.Finish(e.Revision(), uint64(time.Now().Unix())); err == nil && !retiring {
		return report("finish", "")
	}
	return false, nil
}

func (r *Runtime) reconcileManaged(v cluster.View) error {
	// Scheduling previews are refreshed after successful owner/prerequisite
	// reports; every effect still obtains its own current authority.
	currentApps := func() (cluster.View, control.Apps, error) {
		current, err := r.Engine().Read(r.ctx, false)
		if err != nil {
			return current, control.Apps{}, err
		}
		apps, err := r.controlPolicy.ReadApps(current.State)
		return current, apps, err
	}
	err := reconcileManagedPass(r.ctx,
		func() (bool, error) { return r.reconcileManagedOwners(v) },
		func() error {
			current, apps, err := currentApps()
			if err != nil {
				return err
			}
			_, err = r.reconcileAppDNS(r.ctx, current, apps, false)
			return err
		},
		func() error {
			// A workload failure is reported, but advancement still runs:
			// other apps' committed steps must not wait on it.
			var workloadErr error
			if r.workload != nil {
				current, apps, err := currentApps()
				if err != nil {
					return err
				}
				if _, err = r.reconcileAppWorkloads(r.ctx, current, apps); err != nil {
					if r.ctx.Err() != nil {
						return err
					}
					workloadErr = fmt.Errorf("app workload reconciliation: %w", err)
				}
			}
			if err := r.advanceCurrentApps(r.ctx); err != nil {
				return errors.Join(workloadErr, fmt.Errorf("app advancement: %w", err))
			}
			current, apps, err := currentApps()
			if err != nil {
				return errors.Join(workloadErr, err)
			}
			if err = r.expireAppObservations(r.ctx, current, apps); err != nil {
				return errors.Join(workloadErr, fmt.Errorf("app observation expiry: %w", err))
			}
			return workloadErr
		})
	if r.ownerWaits != nil {
		err = errors.Join(err, fmt.Errorf("app owner reconciliation: %w", r.ownerWaits))
	}
	return err
}

type systemTunnels interface{ ReconcileSystem(cluster.View) error }

// failedIsolation ends a managed pass whose tenant isolation failed: sfc-system's
// TUN never waits on the tenants' isolation (lab 2026-12-07: jay4's isolation
// failed and sfc-system stayed down), so it is reconciled before the pass
// returns the failure.
func failedIsolation(err error, v cluster.View, system systemTunnels) error {
	if system == nil {
		return err
	}
	return errors.Join(err, system.ReconcileSystem(v))
}

func (r *Runtime) reconcileManagedOwners(v cluster.View) (dnsVisited bool, err error) {
	r.ownerWaits = nil
	if err := r.recoverCheckerObservations(r.ctx); err != nil {
		return false, err
	}
	r.sweepForeignDevices()
	current, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return false, err
	}
	apps, err := r.controlPolicy.ReadApps(current.State)
	if err != nil {
		return false, err
	}
	if err := r.advanceVolumeFiles(r.ctx, current); err != nil {
		return false, err
	}
	// Containers start further down and from the workload journal: after a
	// boot the isolation comes first (isolation_gate.go).
	if !r.isolation.isolated.Load() {
		r.isolateEarly(current)
	}
	if err := r.advanceNodePause(r.ctx, current, apps); err != nil {
		// A pause that cannot go on never holds up the rest of the pass.
		logsub.Changed(logsub.Engine, "node-pause", "node pause: %v", err)
	}
	if changed, err := r.advanceStandalonePolicies(r.ctx, current, apps); err != nil {
		return false, err
	} else if changed {
		// A connection sample is not completion of the owner pass. Otherwise
		// enough periodically sampled standalones can starve Task preparation
		// and retirement forever. Continue from the committed view, not stale CAS.
		current, err = r.Engine().Read(r.ctx, false)
		if err != nil {
			return false, err
		}
		apps, err = r.controlPolicy.ReadApps(current.State)
		if err != nil {
			return false, err
		}
	}
	if changed, err := r.advanceAppTaskEngineRestarts(r.ctx, current, apps); err != nil {
		return false, err
	} else if changed {
		current, err = r.Engine().Read(r.ctx, false)
		if err != nil {
			return false, err
		}
		apps, err = r.controlPolicy.ReadApps(current.State)
		if err != nil {
			return false, err
		}
	}
	if err = r.advanceTaskRestarts(r.ctx, apps); err != nil {
		return false, err
	}
	v, err = r.Engine().Read(r.ctx, false)
	if err != nil {
		return false, err
	}
	// The projection is borrowed (ReadProjection): this pass only reads it,
	// and the tunnel views, ingress and permits of the same state share the
	// one computation instead of projecting again each (vps1 lab profile
	// 2026-12-08: projections were 14% of sfcd during an app deploy).
	borrowed, err := r.controlPolicy.ReadProjection(v.State)
	if err != nil {
		return false, err
	}
	projection := *borrowed
	apps, err = r.controlPolicy.ReadApps(v.State)
	if err != nil {
		return false, err
	}
	refresh := func(floor uint64) error {
		var err error
		v, err = r.Engine().ReadAtLeast(r.ctx, floor)
		if err != nil {
			return err
		}
		borrowed, err := r.controlPolicy.ReadProjection(v.State)
		if err != nil {
			return err
		}
		projection = *borrowed
		apps, err = r.controlPolicy.ReadApps(v.State)
		return err
	}
	var observedFloor uint64
	changed, held := r.collectAppResultsHolding(r.ctx, v, apps)
	if changed {
		return false, held
	}
	// A held collect is reported once the whole managed pass ran
	// (reconcileManaged), never as this owner pass's failure.
	r.ownerWaits = held
	r.fetchWaveImages(v, apps)
	r.watchImageAnswers(r.ctx, apps)
	// One app's delivery failure holds only that app; it is reported at the
	// end of the pass, after the managed TUN/Bridge sources ran.
	deliveryChanged, heldDelivery, deliveryErr := r.advanceDeliveryController(r.ctx, v, apps)
	if deliveryChanged {
		return false, deliveryErr
	}
	r.ownerWaits = errors.Join(r.ownerWaits, deliveryErr)
	lostChanged, lostErr := r.recordLostListeners(r.ctx, v, apps)
	r.ownerWaits = errors.Join(r.ownerWaits, lostErr)
	if lostChanged {
		return false, nil
	}
	abandonedChanged, abandonedErr := r.closeAbandonedGenerations(r.ctx, v, apps)
	r.ownerWaits = errors.Join(r.ownerWaits, abandonedErr)
	if abandonedChanged {
		return false, nil
	}
	orphanChanged, orphanErr := r.releaseOrphanAddresses(r.ctx, v, apps)
	r.ownerWaits = errors.Join(r.ownerWaits, orphanErr)
	if orphanChanged {
		return false, nil
	}
	changed, heldRetiring, retireErr := r.reconcileAppRetirements(r.ctx, v, apps)
	// A retirement that failed holds only its own app: it is reported at the
	// end of the pass, after the other apps' workloads ran.
	r.ownerWaits = errors.Join(r.ownerWaits, retireErr)
	if changed {
		return false, nil
	}
	if heldRetiring == nil {
		heldRetiring = heldApps{}
	}
	for k := range heldDelivery {
		heldRetiring[k] = struct{}{}
	}
	// A retirement that changed nothing but failed holds only its own app
	// (R18 S6d): the pass goes on for the others and is reported at its end.
	// The held app stays as the last pass left it: its committed state did
	// not move, the isolation below keeps its entries, and the app Bridge
	// and TUN plans leave out held apps (appBridgePlan, appTunnelPlan), so
	// nothing builds or removes its Bridge or TUN. A retirement with an
	// unknown outcome may have half removed them; holding is what keeps them
	// from being built again.
	if r.Engine().IsLeader() {
		var waves []control.AppView
		members, err := r.controlPolicy.Members(v.State)
		if err != nil {
			return false, err
		}
		paused := func(node string) bool { return members.Pause(node).Enabled }
		for _, app := range apps.Records() {
			inventory, exists := apps.Inventory(app.Tenant, app.App)
			if !exists {
				continue
			}
			now := uint64(time.Now().Unix())
			if e, ok := inventory.Execution(); ok {
				// The removed lines stay up until the new ones are healthy.
				reason := strings.Join(e.CloseWaiting(now), "; ")
				if reason != "" {
					reason = "the removed ingress lines stay up until these are healthy: " + reason
				}
				r.noteAppWait(app, inventory.Revision(), "close-lines", reason)
				reason = strings.Join(e.SurgeWaiting(now), "; ")
				if reason != "" {
					reason = "the old containers keep running until this is done: " + reason
				}
				r.noteAppWait(app, inventory.Revision(), "replace", reason)
			}
			oneShot := r.Engine().ClusterFeatures().Has(buildinfo.AppOneShotWaveV1)
			ready := inventory.WithOneShotWave(oneShot).ReplacementReady(now)
			if ready {
				// No wave begins that starts, stops or replaces anything on a
				// paused server: what runs keeps serving until the pause ends.
				reason := ""
				if node := inventory.NextWaveNode(paused); node != "" {
					ready, reason = false, control.PausedReason(members, node)
				}
				r.noteAppWait(app, inventory.Revision(), "pause", reason)
			}
			if e, ok := inventory.Execution(); ok {
				waiting := ""
				if ready {
					var err error
					// Only this app waits when its answers cannot be read.
					if waiting, err = r.waveImagesReady(r.ctx, v, app.Tenant, app.App, e); err != nil {
						waiting = "the server reports cannot be read: " + err.Error()
					}
					ready = waiting == ""
				}
				if waiting != "" {
					waiting = "the old containers keep running until the new images are there: " + waiting
				}
				r.noteAppWait(app, inventory.Revision(), "images", waiting)
			}
			if ready {
				waves = append(waves, app)
			}
		}
		oneShot := r.Engine().ClusterFeatures().Has(buildinfo.AppOneShotWaveV1)
		sent, failed := r.eachApp(r.ctx, &r.appWaves, waves, func(app control.AppView) (bool, error) {
			report := r.newAppProgress(v, app, "advance-wave", "", nil)
			report.OneShotWave = oneShot
			err := r.sendAppProgress(r.ctx, report)
			return err == nil, err
		})
		r.ownerWaits = errors.Join(r.ownerWaits, failed)
		if sent {
			return false, nil
		}
	}
	isolationErr := r.reconcileTenantIsolation(r.ctx, v, projection)
	// A tenant kept closed (ContainIsolation) is reported at the end of the
	// pass, never as this pass's failure: the other tenants go on.
	for _, f := range r.isolationFaults {
		r.ownerWaits = errors.Join(r.ownerWaits, f)
	}
	if isolationErr != nil {
		var system systemTunnels
		if r.tunnel != nil {
			system = r.tunnel
		}
		return false, failedIsolation(isolationErr, v, system)
	}
	// A failing step below is reported at the end of the pass and never keeps
	// the managed TUN sources from running (production 2026-12-10: jay1 and
	// jay2 lost their TUN to one app's error).
	wait := func(what string, err error) {
		if err != nil {
			r.ownerWaits = errors.Join(r.ownerWaits, fmt.Errorf("%s: %w", what, err))
		}
	}
	// Each of managed Bridge sources, route owners, route planes and route
	// flows builds on the one before: a failed step skips the ones after it
	// in this pass instead of running them on a failed prerequisite.
	if r.tunnel != nil {
		wait("retiring route planes", r.tunnel.stopRetiringRoutePlanes(v))
	}
	routeChain := []struct {
		what string
		run  func() error
	}{
		{"managed Bridge sources", func() error { return r.reconcileManagedNetworkBridges(r.ctx, v, projection) }},
		{"route owners", func() error { return r.prepareRouteOwners(r.ctx, v, projection) }},
		{"route planes", func() error {
			if r.tunnel == nil {
				return nil
			}
			return r.tunnel.reconcileRoutePlanes(v, projection)
		}},
		{"route flow collection", func() error { return r.collectActiveRouteFlows(r.ctx, v, projection) }},
	}
	for _, step := range routeChain {
		if err := step.run(); err != nil {
			wait(step.what, err)
			break
		}
	}
	if r.network != nil {
		for _, key := range appBridgePlan(r.Identity.Public, r.network.Keys(), projection, apps, heldRetiring) {
			if err := func() error {
				goal, exists := projection.Goals[key]
				if !exists || goal.Bridge == nil || goal.Goal.Owner != r.Identity.Public {
					if old, err := r.network.View(key); err == nil && old.State.Pending == nil && !old.State.Applied.Present && !old.State.Desired.Present && len(old.Consumers) == 0 {
						return nil
					}
					return fmt.Errorf("local bridge %s has no exact committed app source", key)
				}
				o := v.State.Object(key)
				spec := *goal.Bridge
				spec.Lifecycle = schema.Lifecycle{}
				specRaw, _ := json.Marshal(spec)
				record, viewErr := r.network.View(key)
				known := slices.Contains(r.network.Keys(), key)
				if known && viewErr != nil {
					return viewErr
				}
				retiring := goal.Goal.Lifecycle != nil && goal.Goal.Lifecycle.Drain
				needCreate := !known || record.State.Pending == nil && !record.State.Applied.Present || record.State.Pending != nil && record.State.Pending.Phase == reconcile.Prepared
				capacity := record.Capacity
				if !retiring && needCreate {
					raw, _ := json.Marshal(control.NativeRequest{Source: deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}})
					reply, err := r.appCall(r.ctx, "app-native-permit", raw)
					if err != nil {
						return err
					}
					permit, err := schema.Decode[control.NativePermit](reply.Data)
					if err != nil || permit.Source.Key != key || permit.Source.Generation != o.Generation || permit.Source.Revision != o.Revision || permit.Owner != r.Identity.Public || permit.Kind != "bridge" || permit.Spec != sha256.Sum256(specRaw) || permit.MaxConsumers < 1 {
						return errors.New("app native permit/source mismatch")
					}
					capacity = permit.MaxConsumers
				} else {
					// Quota shrink retains original pins. Missing/revoked policy cannot erase
					// the old capacity or resource; new consumers require fresh authority.
					global, gok := projection.Resources.Quotas.Limit("", goal.Goal.Node)
					scoped, sok := projection.Resources.Quotas.Limit(goal.Goal.Tenant, goal.Goal.Node)
					if gok && sok && min(global.MaxConsumers, scoped.MaxConsumers) > 0 {
						capacity = min(global.MaxConsumers, scoped.MaxConsumers)
					}
				}
				if capacity < 1 {
					return errors.New("app bridge needs committed positive consumer policy")
				}
				active := &spec
				if retiring {
					active = nil
				}
				if err := r.network.Desired(key, o.Revision, o.Generation, active, capacity); err != nil {
					return err
				}
				if err := r.network.Step(r.ctx, key); err != nil {
					return err
				}
				if retiring {
					return nil
				}
				native, err := r.network.Inspect(r.ctx, key)
				if err != nil {
					return err
				}
				now := uint64(time.Now().Unix())
				for _, app := range apps.Records() {
					e, _ := apps.Execution(app.Tenant, app.App)
					stage, ok := e.Stage(key)
					if !bridgeObservable(stage, ok, native, o.Generation, o.Revision, now, r.renewalFresh) {
						continue
					}
					sequence := uint64(1)
					if stage.Observation != nil {
						sequence = stage.Observation.Sequence + 1
						if sequence == 0 {
							return errors.New("app observation sequence exhausted")
						}
					}
					if _, err := r.network.View(key); err != nil {
						return err
					}
					observation := deployment.Observation{Cluster: r.controlPolicy.Cluster, Plan: app.Operation.Plan, Operation: app.Operation.ID, Key: key, Native: native, Owner: r.Identity.Public, Command: state.Digest(*stage.Command), Generation: o.Generation, Revision: o.Revision, Sequence: sequence, At: uint64(time.Now().Unix()), Applied: true}
					observation.Signature = ed25519.Sign(r.Identity.Private, deployment.ObservationBytes(observation))
					index, err := r.sendAppProgressAt(r.ctx, r.newAppProgress(v, app, "observe", key, &observation))
					if err != nil {
						return err
					}
					observedFloor = max(observedFloor, index)
					break
				}
				return nil
			}(); err != nil {
				// One app's Bridge failing holds only it: the rest of the pass,
				// the managed TUN/Bridge sources included, still runs.
				r.ownerWaits = errors.Join(r.ownerWaits, fmt.Errorf("app bridge %s: %w", key, err))
			}
		}
	}
	if r.tunnel != nil {
		if err = r.tunnel.ReconcileManaged(v); err != nil {
			// A stopped server must not stop every other app: when every
			// failure only waits for an unreachable peer or for one peer's
			// path, the pass goes on and reports the wait last
			// (reconcileManaged).
			r.ownerWaits = errors.Join(r.ownerWaits, fmt.Errorf("managed TUN sources: %w", err))
		}
		// Each app sends at most one TUN observation per pass, as before.
		observed := map[appKey]bool{}
		for _, step := range appTunnelPlan(r.Identity.Public, committedTunnels{apps}, heldRetiring) {
			app := step.app
			if observed[appKey{app.Tenant, app.App}] {
				continue
			}
			sent, err := r.observeAppTunnel(v, step, &observedFloor)
			if err != nil {
				// One app's TUN observation failing holds only it.
				if !errors.Is(err, errTunnelPending) {
					err = fmt.Errorf("app %s/%s TUN observation: %w", app.Tenant, app.App, err)
				}
				r.ownerWaits = errors.Join(r.ownerWaits, err)
				continue
			}
			if sent {
				observed[appKey{app.Tenant, app.App}] = true
			}
		}
	}
	if observedFloor != 0 {
		if err := refresh(observedFloor); err != nil {
			return false, err
		}
	}
	referenceFloor, err := r.reconcileAppNetworkReferences(r.ctx, v, apps)
	if err != nil {
		return false, fmt.Errorf("app network references: %w", err)
	}
	if referenceFloor != 0 {
		if err := refresh(referenceFloor); err != nil {
			return false, err
		}
	}
	ingressFloor, ingressErr := r.reconcileManagedIngress(v, projection, apps)
	if ingressFloor != 0 {
		if err := refresh(ingressFloor); err != nil {
			return false, errors.Join(ingressErr, err)
		}
	}
	if ingressErr != nil {
		// A refused listener (its app is retiring, so its permit is denied)
		// holds that listener only. The DNS projection and the DNS owners
		// below carry the closures that release a retiring Task's address;
		// ending the pass here left a whole-app replacement waiting on its
		// address forever (the listener's refusal waited on the Task, the
		// Task's address on DNS, DNS on this pass). The wait is reported
		// last, as for the other owner holds.
		r.ownerWaits = errors.Join(r.ownerWaits, ingressErr)
	}
	// A refused projection is reported with the other owner waits; what
	// comes after it in this pass still runs.
	changed, err = r.projectAppDNS(r.ctx, v, apps, projection)
	if err != nil {
		r.ownerWaits = errors.Join(r.ownerWaits, err)
	} else if changed {
		return false, nil
	}
	if changed, err := r.reconcileAppDNS(r.ctx, v, apps, false); changed || err != nil {
		return true, err
	}
	return true, nil
}

// bridgeObservable is whether an app's stage for a Bridge key still needs an
// observation: it is applied and its last observation is not fresh. An app
// that does not own the key, or is fresh, is skipped so the next one is looked at.
func bridgeObservable(stage deployment.StageRecord, ok bool, native string, generation, revision, now uint64, fresh func(deployment.Observation, uint64) bool) bool {
	if !ok || stage.Command == nil || stage.Result == nil || stage.Result.Code != state.Applied {
		return false
	}
	old := stage.Observation
	return !(old != nil && old.Native == native && old.Generation == generation && old.Revision == revision && old.Applied && !old.Released && !old.Expired && old.At <= now && fresh(*old, now))
}

// observeAppTunnel sends the observation of one applied app TUN step, unless
// it is not open yet (errTunnelPending) or its observation is still fresh.
func (r *Runtime) observeAppTunnel(v cluster.View, step appTunnelStep, floor *uint64) (bool, error) {
	app, stage := step.app, step.stage
	if err := r.tunnel.Serving(step.key); err != nil {
		return false, err
	}
	native, err := r.tunnel.manager.Inspect(r.ctx, step.key)
	if err != nil {
		return false, err
	}
	if r.freshAppObservation(stage, native, false) {
		return false, nil
	}
	observation, err := r.appObservation(app, stage, native, false)
	if err != nil {
		return false, err
	}
	if _, err = r.tunnel.manager.View(step.key); err != nil {
		return false, err
	}
	observation.Signature = ed25519.Sign(r.Identity.Private, deployment.ObservationBytes(observation))
	index, err := r.sendAppProgressAt(r.ctx, r.newAppProgress(v, app, "observe", step.key, &observation))
	if err != nil {
		return false, err
	}
	*floor = max(*floor, index)
	return true, nil
}

// Native reconciliation can cross several committed owner reports. Prepare
// against a fresh local view, rather than signing the projection's old CAS.
// The reducer still checks the exact root/app CAS and current authority.
func (r *Runtime) advanceCurrentApps(ctx context.Context) error {
	current, err := r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	apps, err := r.controlPolicy.ReadApps(current.State)
	if err != nil {
		return err
	}
	return r.advanceApps(ctx, current, apps)
}

func (r *Runtime) managedObservation(observation ModuleObservation) (json.RawMessage, error) {
	r.mu.RLock()
	if err := errors.Join(r.moduleError, r.imageBuild.err); err != nil {
		observation.ModuleError = err.Error()
	}
	if r.volume.backupError != nil {
		observation.VolumeError = r.volume.backupError.Error()
	}
	r.mu.RUnlock()
	return json.Marshal(observation)
}

func (r *Runtime) observeManaged(ctx context.Context, key string, v cluster.View) (json.RawMessage, error) {
	projection, err := r.controlPolicy.BorrowedProjection(v.State)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(key, services.ManagedDNSPrefix) {
		owner, err := r.managedDNSObservationOwner(v, key)
		if err != nil {
			return nil, err
		}
		return owner.observeAppDNS(ctx, key, v)
	}
	if owner, found := r.managedObservationOwner(v, projection, key); found && owner != r {
		return owner.observeManaged(ctx, key, v)
	}
	if source, exists := projection.ManagedSources[key]; exists {
		return r.observeManagedNetwork(ctx, key, v, projection, source)
	}
	goal, ok := projection.Goals[key]
	if !ok || goal.Goal.Owner != r.Identity.Public || r.network == nil {
		return nil, errors.New("local managed bridge unavailable")
	}
	o := v.State.Object(key)
	if goal.Goal.Kind == "dns" {
		return r.observeAppDNS(ctx, key, v)
	}
	if goal.Goal.Kind == "task" && r.workload != nil {
		record, e := r.workload.View(key)
		if e != nil {
			return nil, e
		}
		status, e := r.workload.Status(ctx, key)
		observation := ModuleObservation{Schema: 1, Key: key, Local: v.Local, Revision: o.Revision, Generation: o.Generation, NativeID: status.NativeID, Journal: compact(record)}
		observation.Ready = e == nil && status.Ready && record.State.Pending == nil && record.State.Applied.Present && record.State.Applied.Generation == o.Generation && record.State.Desired.Revision == o.Revision && (goal.Goal.Lifecycle == nil || !goal.Goal.Lifecycle.Drain)
		var diagnosticErr error
		observation.CheckerRuns, observation.CheckerRunsTotal, diagnosticErr = r.taskCheckerRuns(deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision})
		if diagnosticErr != nil {
			observation.CheckerError = "local checker diagnostic unavailable"
		}

		if e != nil {
			observation.Error = e.Error()
		}
		return r.managedObservation(observation)
	}
	if goal.Ingress != nil && r.ingress != nil {
		status, e := r.ingress.Observe(key)
		observation := ModuleObservation{Schema: 1, Key: key, Local: v.Local, Revision: o.Revision, Generation: o.Generation, Ingress: &status, Ready: e == nil && status.Ready && status.Revision == o.Revision && status.Generation == o.Generation}
		if e != nil {
			observation.Error = e.Error()
		} else {
			apps, readErr := r.controlPolicy.ReadApps(v.State)
			if readErr != nil {
				return nil, readErr
			}
			observation.NativeID, readErr = r.ingressNativeBinding(v.State, apps, goal.Goal, key, o, *goal.Ingress, false)
			if readErr != nil {
				return nil, readErr
			}
		}
		return r.managedObservation(observation)
	}
	if goal.Tunnel != nil && r.tunnel != nil {
		record, err := r.tunnel.manager.View(key)
		if err != nil {
			return nil, err
		}
		observation := ModuleObservation{Schema: 1, Key: key, Local: v.Local, Revision: o.Revision, Generation: o.Generation, Journal: compact(record)}
		observation.NativeID, err = r.tunnel.manager.Inspect(ctx, key)
		if err == nil {
			err = r.tunnel.Ready(key)
		}
		observation.Ready = err == nil
		if err != nil {
			observation.Error = err.Error()
		}
		status, _ := r.tunnel.Observe(key)
		observation.Tunnel = &status
		return r.managedObservation(observation)
	}
	if goal.Bridge == nil {
		return nil, errors.New("unsupported managed observation")
	}
	record, err := r.network.View(key)
	if err != nil {
		return nil, err
	}
	observation := ModuleObservation{Schema: 1, Key: key, Local: v.Local, Revision: o.Revision, Generation: o.Generation, Journal: compact(record)}
	observation.NativeID, err = r.network.Inspect(ctx, key)
	observation.Ready = err == nil
	if err != nil {
		observation.Error = err.Error()
	}
	return r.managedObservation(observation)
}

// appProgressHoldKey names one app's report stream for the rejection hold.
// A report with an observation (observe, release-inputs, volume-ready) is
// never held: each carries a fresh fact, not a resend of the same one.
func appProgressHoldKey(report control.AppProgress) (string, bool) {
	return "app/" + report.Tenant + "/" + report.App + "/" + report.Action + "/" + report.Key, report.Observation == nil
}

// explainAppFinish names why a finish report is refused on the local view:
// the finish branch first, then the module step or validator check.
func (r *Runtime) explainAppFinish(s state.State, report control.AppProgress) string {
	if why := r.controlPolicy.ExplainAppFinish(s, report); why != "" {
		return why
	}
	cmd, err := report.Command()
	if err != nil {
		return "REPORT_UNRESOLVED"
	}
	if why := r.explainModuleCommand(s, cmd); why != "" {
		return why
	}
	return "UNEXPLAINED"
}

// appReportRefusedFor bounds how long an exact refused report is not sent
// again while nothing it names has changed: the cluster's verdict may also
// move with state the report does not name (members, catalog).
const appReportRefusedFor = 10 * time.Minute

type appRefusedReport struct {
	fingerprint string
	at          time.Time
}

func appReportFingerprint(report control.AppProgress) string {
	return fmt.Sprintf("%d/%d/%s/%s/%s", report.Expected, report.RootRevision, report.Stage, report.Operation, report.Key)
}

// noteAppReportRefused remembers a report the reducer refused with a verdict
// that only a change can lift (Invalid, NotMet, Forbidden). Each refusal is a
// Raft entry and a ledger receipt, so resending it every pass writes for
// nothing.
func (r *Runtime) noteAppReportRefused(hold string, report control.AppProgress, code state.Code, now time.Time) {
	if code != state.Invalid && code != state.NotMet && code != state.Forbidden {
		return
	}
	r.appRefused.Store(hold, appRefusedReport{appReportFingerprint(report), now})
}

// appReportRefused is true while the same report (same app revision, same
// book revision, same stage) was refused and nothing has changed since.
func (r *Runtime) appReportRefused(hold string, report control.AppProgress, now time.Time) bool {
	v, ok := r.appRefused.Load(hold)
	if !ok {
		return false
	}
	refused := v.(appRefusedReport)
	if refused.fingerprint != appReportFingerprint(report) || now.Sub(refused.at) > appReportRefusedFor {
		r.appRefused.Delete(hold)
		return false
	}
	return true
}
