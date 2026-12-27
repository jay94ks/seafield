// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/logsub"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/vps"
)

// The leader drives VPS servers (devel/design/vps-nodes.md §4). Provider
// results that later servers need (the instance ID, its address, a
// failure) go to Raft as one vps-report; polling state stays in memory.

const (
	vpsTick = 15 * time.Second
)

// vpsCredential opens account's sealed key pair. Only a voter can: the data
// key is in its own box, or comes from another voter.
func (r *Runtime) vpsCredential(account control.VPSAccount) (vps.Credential, error) {
	base := r.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, 15*time.Second)
	defer cancel()
	key, err := r.openDataKey(ctx, providerKeyItem(account.Credential.KeyID), account.Credential.KeyID)
	if err != nil {
		return vps.Credential{}, r.unreadableProviderKey(ctx, account, err)
	}
	defer clear(key)
	sealed := account.Credential
	if sealed.Box, err = r.dataPayload(ctx, providerKeyItem(sealed.KeyID), sealed.Digest); err != nil {
		return vps.Credential{}, r.unreadableProviderKey(ctx, account, err)
	}
	return vps.Open(sealed, key)
}

// errProviderKeyLost is the fixed reason when a provider key was lost in a force
// removal.
var errProviderKeyLost = errors.New("the provider key was lost when a node was removed; replace the key of the account")

// unreadableProviderKey is the answer when account's key could not be opened:
// errProviderKeyLost when a force removal accepted losing it (looked at only
// after opening failed), else cause.
func (r *Runtime) unreadableProviderKey(ctx context.Context, account control.VPSAccount, cause error) error {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local || !r.controlPolicy.LostSecret(view.State, control.HolderProvider, hex.EncodeToString(account.Credential.KeyID[:]), account.Credential.Digest) {
		return cause
	}
	logsub.Changed(logsub.Members, "provider-key-lost/"+account.Name, "provider account %s: its key was lost when a node was removed; replace the key (sfcli provider key)", account.Name)
	return errProviderKeyLost
}

func (r *Runtime) vpsLoop() {
	sshTried := map[string]time.Time{} // SSH work is paced in memory only
	mem := r.vps.sshMemory()           // SSH host keys and setup keys, this leader only
	r.goLoop("vps", vpsTick, nil, loopAfterTick, func() {
		if !r.Engine().IsLeader() {
			r.vps.watcher.reset()
			return
		}
		// Long enough for one SSH step (vpsSSHTimeout, which holds a join
		// of up to vpsJoinTimeout): a shorter round cut every join at the
		// same moment its own timeout would have reported why.
		ctx, cancel := context.WithTimeout(r.ctx, vpsSSHTimeout+time.Minute)
		if err := r.vpsStep(ctx, sshTried, mem); err != nil {
			logsub.Warnf(logsub.Members, "vps: %s", vpsLogCause(err))
		}
		if err := r.ownedVPSStep(ctx, sshTried, mem); err != nil {
			logsub.Warnf(logsub.Members, "owned-vps: step failed: %s", vpsLogCause(err))
		}
		sweepSetupKeys(ctx, mem, sshTried, time.Now(), dialVPSShell)
		if local, err := r.Engine().Read(ctx, false); err == nil && ownedRunningAny(r.controlPolicy, local.State) && r.vps.watcher.owned.due(time.Now()) {
			if err := r.ownedWatchRound(ctx, r.vps.watcher.owned, time.Now()); err != nil {
				logsub.Warnf(logsub.Members, "owned-vps: watch failed: %s", vpsLogCause(err))
			}
		}
		// The cost watch needs the provider only while a server runs.
		if local, err := r.Engine().Read(ctx, false); err == nil && vpsRunningAny(r.controlPolicy, local.State) && r.vps.watcher.due(time.Now()) {
			if err := r.vpsWatchRound(ctx, r.vps.watcher, time.Now()); err != nil {
				logsub.Warnf(logsub.Members, "vps: watch: %s", vpsLogCause(err))
			}
		}
		if local, err := r.Engine().Read(ctx, false); err == nil && vpsRunningAny(r.controlPolicy, local.State) && r.vps.watcher.guardDue(time.Now()) {
			if err := r.vpsGuardRound(ctx, r.vps.watcher, time.Now()); err != nil {
				logsub.Warnf(logsub.Members, "vps: guard: %s", vpsLogCause(err))
			}
		}
		cancel()
	})
}

func (r *Runtime) vpsStep(ctx context.Context, sshTried map[string]time.Time, mem *vpsSSHMemory) error {
	// An idle cluster costs no quorum read: the local view says whether any
	// server needs the provider at all.
	local, err := r.Engine().Read(ctx, false)
	if err != nil || !vpsBusy(r.controlPolicy, local.State, r.vpsFailDelete()) {
		return err
	}
	v, err := r.currentView(ctx)
	if err != nil {
		return err
	}
	catalog, err := r.controlPolicy.VPS(v.State)
	if err != nil {
		return err
	}
	vpsAccounts, err := r.controlPolicy.VPSAccounts(v.State)
	if err != nil {
		return err
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil || !members.VoterKey(r.commandIdentity().Public) {
		return err
	}
	for _, server := range catalog.Servers {
		if server.Phase == control.VPSInstalling && vpsJoined(managedTarget(r.controlPolicy.Cluster, server), members) {
			return r.reportVPS(ctx, v.State, string(server.Name), vpsOutcome{Action: control.VPSRunning})
		}
		if server.Phase == control.VPSInstalling {
			if server.Invitation == nil {
				// Enrolled (ingress or SSH): sign its invitation once.
				if inv, ok := r.vpsInvitation(v, members, managedTarget(r.controlPolicy.Cluster, server)); ok {
					return r.reportVPS(ctx, v.State, string(server.Name), vpsOutcome{Action: control.VPSInvited, Invitation: inv})
				}
			}
			entry, entered := vpsMember(members, server.NodeID(r.controlPolicy.Cluster))
			if r.vps.retries.take(string(server.Name)) {
				delete(sshTried, string(server.Name)) // an admin asked: now
			}
			if vpsSSHPending(server, entry, entered) && time.Now().After(sshTried[string(server.Name)]) {
				sshTried[string(server.Name)] = time.Now().Add(vpsSSHRetry)
				account, _ := vpsAccounts.Account(server.Account)
				target := managedTarget(r.controlPolicy.Cluster, server)
				err := r.vpsSSHStep(ctx, v, account, target, entered, mem)
				if mem.reached(target.Name + "/" + target.PublicIP) {
					// Logged in once: the next step may come soon (Jay
					// 2026-12-10 00:23 KST); paced from the step's end.
					sshTried[string(server.Name)] = time.Now().Add(vpsSSHRetryReached)
				}
				if err != nil {
					var settling *vpsSettlingError
					if errors.As(err, &settling) {
						sshTried[string(server.Name)] = settling.At
						if note := err.Error(); r.vps.noteChanged("settle/"+string(server.Name), note) {
							logsub.Infof(logsub.Members, "vps: %s: %s", server.Name, note)
						}
					} else {
						logsub.Warnf(logsub.Members, "vps: ssh install of %s: %v", server.Name, err)
					}
				}
				return nil
			}
			continue
		}
		if server.Phase == control.VPSFailed && r.vpsFailDelete() {
			// Failed before every server knew the failed-to-deleting move
			// (or under 0.1.0): delete it now, keeping its failure.
			return r.reportVPS(ctx, v.State, string(server.Name), vpsOutcome{Action: control.VPSFailed, InstanceID: server.InstanceID, Failure: server.Failure})
		}
		if server.Phase != control.VPSCreating && server.Phase != control.VPSDeleting && server.Phase != control.VPSStopping && server.Phase != control.VPSStarting {
			continue
		}
		if server.Phase == control.VPSStopping && time.Now().Unix() < server.StopAfter {
			continue // the DNS wait is not over
		}
		account, ok := vpsAccounts.Account(server.Account)
		vendor, known := vps.LookupManaged(account.Vendor)
		if !ok || !known {
			if r.vps.noteChanged("account/"+string(server.Name), server.Account) {
				logsub.Warnf(logsub.Members, "vps: %s: %s: no account %q with a managed vendor; nothing is sent", server.Name, server.Phase, server.Account)
			}
			continue
		}
		cred, err := r.vpsCredential(account)
		if err != nil {
			return err
		}
		p := vendor.New(cred, r.vps.env)
		if server.Phase == control.VPSStopping || server.Phase == control.VPSStarting {
			key := "power/" + server.Name
			outcome, sent := powerVPS(ctx, p, server, time.Now().After(sshTried[string(key)]))
			if sent {
				sshTried[string(key)] = time.Now().Add(vpsPowerRetry)
			}
			if outcome.Action != "" {
				return r.reportVPS(ctx, v.State, string(server.Name), outcome)
			}
			continue
		}
		if server.Phase == control.VPSDeleting {
			outcome := deleteVPSInstance(ctx, p, server, time.Now(), r.vps.createdID(vpsCreatedKey(server)), vpsTakenIDs(catalog, string(server.Name)), r.controlPolicy.VPSCreateWait(v.State))
			if outcome.Note != "" && r.vps.noteChanged("delete/"+string(server.Name), outcome.Note) {
				logsub.Warnf(logsub.Members, "vps: %s: still deleting: %s", server.Name, outcome.Note)
			}
			if outcome.Action != "" {
				return r.reportVPS(ctx, v.State, string(server.Name), outcome)
			}
			continue
		}
		outcome := lookupVPSCreate(ctx, p, server, time.Now(), r.vps.createdID(vpsCreatedKey(server)), vpsTakenIDs(catalog, string(server.Name)), r.controlPolicy.VPSCreateWait(v.State))
		if outcome.Note != "" && r.vps.noteChanged(vpsCreatedKey(server), outcome.Note) {
			logsub.Infof(logsub.Members, "vps: %s: still creating: %s", server.Name, outcome.Note)
		}
		if outcome.Action == "" {
			continue
		}
		if outcome.Action == control.VPSInstalling {
			// The new server installs exactly this leader's sfcd.
			build, err := selfBuild()
			if err != nil {
				return err
			}
			outcome.Build = &build
		}
		if err := r.reportVPS(ctx, v.State, string(server.Name), outcome); err != nil {
			return err
		}
		if outcome.Action == control.VPSCreateSent {
			// Committed first, so this is the only create this server
			// ever gets, whatever happens to the reply or the leader.
			id, failed := sendVPSCreate(ctx, p, server, server.Tag(r.controlPolicy.Cluster))
			if id != "" {
				r.vps.rememberCreated(vpsCreatedKey(server), id)
				logsub.Infof(logsub.Members, "vps: %s: created instance %s", server.Name, id)
			}
			if failed.Action != "" {
				after, err := r.currentView(ctx)
				if err != nil {
					return err
				}
				return r.reportVPS(ctx, after.State, string(server.Name), failed)
			}
		}
		return nil // the root revision moved; the next tick reads it again
	}
	return nil
}

// failDelete: failed records need the leader too (member-vps-fail-delete-v1
// on every server); without it a failed record waits for an admin.
func vpsBusy(p control.Policy, s state.State, failDelete bool) bool {
	catalog, err := p.VPS(s)
	if err != nil {
		return false
	}
	members, err := p.Members(s)
	if err != nil {
		return false
	}
	for _, server := range catalog.Servers {
		if server.Phase == control.VPSFailed && failDelete || server.Phase == control.VPSCreating || server.Phase == control.VPSDeleting || server.Phase == control.VPSStopping || server.Phase == control.VPSStarting || server.Phase == control.VPSInstalling && vpsJoined(managedTarget(p.Cluster, server), members) {
			return true
		}
		e, ok := vpsMember(members, server.NodeID(p.Cluster))
		if ok && server.Phase == control.VPSInstalling && server.Invitation == nil && e.Phase == membership.Invited || vpsSSHPending(server, e, ok) {
			return true
		}
	}
	return false
}

func (r *Runtime) reportVPS(ctx context.Context, s state.State, server string, o vpsOutcome) error {
	now := time.Now().Unix()
	if o.Action == control.VPSFailed && r.vpsFailDelete() {
		// A failed create is an error, not a server to keep (Jay
		// 2026-12-10 00:37 KST): it goes to deleting at once.
		o.Delete = true
	}
	if o.Cap != nil {
		c := *o.Cap
		c.At, c.Month = now, vps.MonthOf(time.Unix(now, 0))
		o.Cap = &c
	}
	report := control.VPSReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Server: nodeid.Name(server), Action: o.Action,
		InstanceID: o.InstanceID, PublicIP: o.PublicIP, Failure: o.Failure, Build: o.Build, Invitation: o.Invitation, Cap: o.Cap, Delete: o.Delete, RootRevision: s.Object(control.VPSKey).Revision, Epoch: s.ModuleEpoch(), At: uint64(now)}
	report.Signature = r.sign(control.VPSReportBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = r.reportRaw(ctx, "vps-report", raw, access.ErrConflict)
	return err
}

// vpsOutcome is what one creating tick found. An empty Action means "look
// again on the next tick".
type vpsOutcome struct {
	Action, InstanceID, PublicIP, Failure string
	Build                                 *control.VPSBuild
	Invitation                            *membership.Invitation
	Cap                                   *control.VPSCapStop // capped: the leader fills At and Month
	// Delete asks, with failed, for the failed create to be deleted at
	// once (member-vps-fail-delete-v1; reportVPS sets it).
	Delete bool
	// Note says why a creating server did not move (logged when it
	// changes; never reported).
	Note string
}

// lookupVPSCreate moves one creating server forward by reading the
// provider only. With no create sent it asks for create-sent: that report
// is committed before the one and only Create (sendVPSCreate), so a slow
// vendor, a create whose reply was lost, or a new leader can never make a
// second billed instance.
//
// The instance is handled by the vendor's instance ID alone (iwinv
// instance_id, INSTANCE-...: the ID every instance call takes;
// devel/design/vps-nodes.md §1). It is the ID the Create answered: known
// holds it in this leader's memory until instance-created puts it on the
// record, and from then on the instance is read by the record's ID. No
// name, zone or description is ever used to find an instance. A Create
// whose answer was lost leaves no ID: the record fails with TIMEOUT at the
// deadline and the leader's log says to check the vendor console.
func lookupVPSCreate(ctx context.Context, p vps.ManagedProvider, server control.VPSServer, now time.Time, known string, taken []string, wait time.Duration) vpsOutcome {
	since := server.CreatedAt
	if server.CreateSentAt != 0 {
		since = server.CreateSentAt
	}
	late := now.Sub(time.Unix(since, 0)) > wait
	if server.CreateSentAt == 0 {
		if late {
			return vpsOutcome{Action: control.VPSFailed, Failure: "TIMEOUT"}
		}
		return vpsOutcome{Action: control.VPSCreateSent}
	}
	id := server.InstanceID
	if id == "" && known != "" && !slices.Contains(taken, known) {
		return vpsOutcome{Action: control.VPSInstanceCreated, InstanceID: known}
	}
	if id == "" {
		if late {
			logsub.Warnf(logsub.Members, "vps: %s: no instance ID came back from the create (its answer was lost); check the vendor console for an instance named %s in %s", server.Name, server.Name, server.Zone)
			return vpsOutcome{Action: control.VPSFailed, Failure: "TIMEOUT"}
		}
		return vpsOutcome{} // the Create may still be answering on this leader
	}
	in, err := p.Instance(ctx, id)
	switch {
	case err == nil:
		out := vpsCreateProgress(in, late)
		if out.Action == "" {
			out.Note = fmt.Sprintf("instance %s: status %s, public IPv4 %t, fields %s", id, in.Status, in.PublicIPv4 != "", strings.Join(in.Keys, ","))
		}
		return out
	case late:
		return vpsOutcome{Action: control.VPSFailed, InstanceID: id, Failure: "TIMEOUT"}
	case vps.KindOf(err) == vps.KindNotFound:
		return vpsOutcome{Note: fmt.Sprintf("instance %s: not found by its ID yet", id)}
	}
	out := vpsCreateError(err, id)
	if out.Action == "" {
		out.Note = fmt.Sprintf("instance %s: read failed: %s", id, vpsReadCause(err))
	}
	return out
}

// vpsCreateProgress is the outcome for our instance in: installing once it
// is active with an address, failed on a vendor error or past the deadline.
func vpsCreateProgress(in vps.Instance, late bool) vpsOutcome {
	switch {
	case in.Status == vps.StatusActive && in.PublicIPv4 != "":
		return vpsOutcome{Action: control.VPSInstalling, InstanceID: in.ID, PublicIP: in.PublicIPv4}
	case in.Status == vps.StatusError:
		return vpsOutcome{Action: control.VPSFailed, InstanceID: in.ID, Failure: "INSTANCE_ERROR"}
	case late:
		return vpsOutcome{Action: control.VPSFailed, InstanceID: in.ID, Failure: "TIMEOUT"}
	}
	return vpsOutcome{}
}

// vpsCreatedKey names one creation of server for vpsState.created (a
// record deleted and made again under the same name is another key).
func vpsCreatedKey(server control.VPSServer) string {
	return string(server.Name) + "@" + strconv.FormatInt(server.CreatedAt, 10)
}

// vpsTakenIDs is the instance IDs the records other than name hold.
func vpsTakenIDs(c control.VPSCatalog, name string) []string {
	var out []string
	for _, v := range c.Servers {
		if v.Name != nodeid.Name(name) && v.InstanceID != "" {
			out = append(out, v.InstanceID)
		}
	}
	return out
}

// sendVPSCreate sends the single Create after create-sent is committed. A
// refusal is a failure; an unknown result is settled by lookups. It returns
// the instance ID the vendor answered ("" when the answer was lost).
// The tag goes into the description for a person reading the vendor
// console; iwinv's API never returns it, so the instance ID is the only
// link sfcd uses.
func sendVPSCreate(ctx context.Context, p vps.ManagedProvider, server control.VPSServer, tag string) (string, vpsOutcome) {
	in, err := p.Create(ctx, vps.CreateRequest{Name: string(server.Name), Description: tag, Zone: server.Zone, Image: server.Image, Flavor: server.Flavor, SSHKeys: server.SSHKeys, Script: server.Script})
	if err == nil {
		return in.ID, vpsOutcome{}
	}
	return "", vpsCreateError(err, "")
}

// vpsPowerRetry paces Shutdown and Start: a vendor job takes a while and
// the next request waits for the instance to settle.
const vpsPowerRetry = 2 * time.Minute

// powerVPS moves a stopping or starting server forward. It reads the
// instance first: off (stopping) or active (starting) is the result to
// report; otherwise it asks the vendor, at most once per vpsPowerRetry
// (mayAsk), and reports sent so the caller paces the next request.
func powerVPS(ctx context.Context, p vps.ManagedProvider, server control.VPSServer, mayAsk bool) (outcome vpsOutcome, sent bool) {
	in, err := p.Instance(ctx, server.InstanceID)
	if vps.KindOf(err) == vps.KindNotFound {
		logsub.Infof(logsub.Members, "vps: %s: instance %s is not at the provider; delete the server with 'sfcli vps delete'", server.Name, server.InstanceID)
	}
	if err != nil {
		return vpsOutcome{}, false
	}
	stopping := server.Phase == control.VPSStopping
	switch status := in.Status; {
	case stopping && status == vps.StatusOff:
		return vpsOutcome{Action: control.VPSStopped}, false
	case !stopping && status == vps.StatusActive:
		return vpsOutcome{Action: control.VPSStarted}, false
	case status == vps.StatusWorking || status == vps.StatusPending || !mayAsk:
		return vpsOutcome{}, false
	}
	if stopping {
		_ = p.Shutdown(ctx, server.InstanceID) // the next read settles it
	} else {
		_ = p.Start(ctx, server.InstanceID)
	}
	return vpsOutcome{}, true
}

// vpsMembers is what vpsMember reads of membership.Directory.
type vpsMembers interface {
	Entry(id string) (membership.Entry, bool)
	Gone(id string) bool
}

// vpsMember is the member entry of a VPS server's id, if it is a server of
// this cluster now. A removed node's kept record is not (lab 2026-12-02: a
// new iwtest1 never got its SSH install because the removed iwtest1's
// ready entry counted as joined); with node ids a new server never shares
// the old one's id, and the check stays as a guard.
func vpsMember(members vpsMembers, id string) (membership.Entry, bool) {
	e, ok := members.Entry(id)
	if !ok || members.Gone(id) {
		return membership.Entry{}, false
	}
	return e, true
}

// vpsJoined reports whether an installing server's invited key is a full
// member now, so the server moves to running.
func vpsJoined(server vpsTarget, members membership.Directory) bool {
	if server.Invitation == nil {
		return false
	}
	e, ok := members.Entry(server.Node)
	return ok && membership.FullMember(e) && e.JoinID == server.JoinID && e.CurrentPeer().Key == server.Invitation.Target.Key && !members.Gone(server.Node)
}

// deleteVPSInstance deletes a deleting server's instance by its instance
// ID. Once the vendor accepted the delete (or has no such instance) the
// record goes. A record with no instance ID never had a Create, or its
// Create reply was lost and the creating lookup never found the instance:
// it is not searched for by name here (a delete is final, and a person's
// same-named instance must stay), so after the create timeout the record
// goes with a warning to check the vendor console.
func deleteVPSInstance(ctx context.Context, p vps.ManagedProvider, server control.VPSServer, now time.Time, known string, taken []string, wait time.Duration) vpsOutcome {
	id := server.InstanceID
	if id == "" && known != "" && !slices.Contains(taken, known) {
		id = known // Create answered it, but the delete came before instance-created
	}
	if id == "" {
		if server.CreateSentAt == 0 {
			return vpsOutcome{Action: control.VPSDeleted} // no Create was ever sent
		}
		if vpsCreateRefused(server.Failure) {
			// The vendor answered the Create with a refusal: no instance
			// was made, so nothing can turn up late.
			return vpsOutcome{Action: control.VPSDeleted}
		}
		if now.Sub(time.Unix(server.CreateSentAt, 0)) <= wait {
			return vpsOutcome{} // a late instance may still get its ID recorded
		}
		logsub.Warnf(logsub.Members, "vps: %s: deleted without an instance ID (the create reply was lost); check the vendor console for an instance named %s in %s", server.Name, server.Name, server.Zone)
		return vpsOutcome{Action: control.VPSDeleted}
	}
	if err := p.Delete(ctx, id); err != nil && vps.KindOf(err) != vps.KindNotFound {
		// iwinv answers DELETED_OR_WORKING_INSTANCE (BUSY) both for an
		// instance at work and for one already gone; the detail read
		// tells them apart (gone = no such instance).
		in, rerr := p.Instance(ctx, id)
		if vps.KindOf(rerr) == vps.KindNotFound {
			// Said once: if a live instance were ever read back without
			// this ID, it would keep billing with no record left.
			logsub.Infof(logsub.Members, "vps: %s: delete %s answered %s; detail read did not return this instance; record removed (check the vendor console if it is still listed)", server.Name, id, vpsReadCause(err))
			return vpsOutcome{Action: control.VPSDeleted}
		}
		// Tried again on the next tick; the note says why, once per change.
		note := "delete " + id + ": " + vpsReadCause(err) + "; detail read: "
		if rerr != nil {
			note += vpsReadCause(rerr)
		} else {
			note += "status " + string(in.Status) + " (vendor " + strconv.Quote(in.VendorStatus) + ", fields " + strings.Join(in.Keys, ",") + ")"
		}
		return vpsOutcome{Note: note}
	}
	return vpsOutcome{Action: control.VPSDeleted}
}

// vpsCreateError turns a provider error into a failure, or into "try again"
// when the effect is unknown or may pass.
func vpsCreateError(err error, instance string) vpsOutcome {
	switch kind := vps.KindOf(err); kind {
	case vps.KindTransport, vps.KindProtocol, vps.KindBusy, "":
		return vpsOutcome{}
	default:
		return vpsOutcome{Action: control.VPSFailed, InstanceID: instance, Failure: string(kind)}
	}
}

// vpsCreateRefused reports whether failure is the vendor's answer to the
// Create itself (vpsCreateError): the vendor made no instance. TIMEOUT
// (no answer read) and INSTANCE_ERROR (an instance that broke) are not.
func vpsCreateRefused(failure string) bool {
	return failure != "" && failure != "TIMEOUT" && failure != "INSTANCE_ERROR"
}

// vpsFailDelete reports whether every server knows a failed create goes
// to deleting by the leader's report alone.
func (r *Runtime) vpsFailDelete() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberVPSFailDeleteV1)
}

// vpsReadCause names a provider read failure: kind and vendor code only.
func vpsReadCause(err error) string {
	var e *vps.Error
	if errors.As(err, &e) {
		return e.Error()
	}
	return "transport"
}

func vpsLogCause(err error) string {
	if k := vps.KindOf(err); k != "" {
		return "provider " + string(k)
	}
	return "cluster read failed"
}
