// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"maps"
	"os"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/peercred"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfev"
)

// sfev.sock on this server (design: devel/proposals/sfev-sock.md). Each
// running container whose spec asks for a secret socket gets one
// sfev.Endpoint in its socket directory, anchored on the container's init
// process. Values are read only when the app asks (or a watch is open and
// the approved read-set changed), through the same quorum permit and holder
// reads as file inputs, filtered to the binding's socket grants. Only the
// values a container was given stay, in memory, for masking its logs
// (socketHistory).
type secretSockets struct {
	mu      sync.Mutex
	open    map[string]*secretSocket // workload task key
	running bool                     // secretSocketLoop started
	// served is, per task key, every value this sfcd gave the task's
	// container over its socket (see socketHistory).
	served map[string]*socketHistory
}

// socketHistory is what one container was given over its socket, kept in
// memory only so its logs stay masked: the app may print any value it ever
// held, also after a renewal or while the next one waits for a redeploy.
// It outlives a closed or reopened endpoint (a restart keeps the container
// and its logs) and is dropped when the task's container is replaced or
// the task leaves this server. Never written anywhere.
type socketHistory struct {
	native string
	// created is the container's creation time (zero if unknown).
	created time.Time
	// first is the lowest socket generation recorded.
	first  uint64
	values map[string]string // label -> value
}

// sfcdStarted is when this sfcd process started: a container created
// later was only ever served by it, so its history is complete.
var sfcdStarted = time.Now()

// socketHistoryComplete reports whether everything a container created at
// created was given over its socket is known: it was created after this
// sfcd started, or the history reaches the binding's first generation.
// Otherwise (an sfcd restart after a renewal) its logs are refused.
func socketHistoryComplete(created time.Time, first uint64) bool {
	return created.After(sfcdStarted) || (first != 0 && first <= 1)
}

func (h *socketHistory) add(generation uint64, values map[string]string) {
	if h.first == 0 || generation < h.first {
		h.first = generation
	}
	held := map[string]bool{}
	for _, v := range h.values {
		held[v] = true
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		v := values[k]
		if held[v] {
			continue
		}
		label := k
		for n := 2; ; n++ {
			if _, used := h.values[label]; !used {
				break
			}
			label = fmt.Sprintf("%s #%d", k, n)
		}
		h.values[label], held[v] = v, true
	}
}

type secretSocket struct {
	endpoint *sfev.Endpoint
	anchor   peercred.Process
	native   string
	pid      int
	// request is the task binding the values are read for; a renewal
	// replaces it without closing the connection (guarded by
	// secretSockets.mu).
	request control.AppBindingRequest
	// readSet is the last socket read-set this server's replica named;
	// a different one means a watch should read again.
	readSet [32]byte
	denied  bool
	// generation is the binding's socket generation request names.
	generation uint64
	// anchorDoubt: the pidfd said ended while the engine said running
	// (logged once).
	anchorDoubt bool
	// created is the container's creation time.
	created time.Time
}

// errSocketHistory: the container was given values this sfcd never saw
// (it restarted after a renewal), so its logs cannot be masked.
var errSocketHistory = errors.New("secret socket values given before this sfcd started are unknown; logs return once the container is replaced")

// recordServed adds values given to task key's container native at socket
// generation to its history, starting over for a new container.
func (r *Runtime) recordServed(key, native string, created time.Time, generation uint64, values map[string]string) {
	r.secretSockets.mu.Lock()
	defer r.secretSockets.mu.Unlock()
	if r.secretSockets.served == nil {
		r.secretSockets.served = map[string]*socketHistory{}
	}
	h := r.secretSockets.served[key]
	if h == nil || h.native != native {
		h = &socketHistory{native: native, created: created, values: map[string]string{}}
		r.secretSockets.served[key] = h
	}
	h.add(generation, values)
}

// errSocketPending: the binding no longer matches a committed secret
// revision and waits for its renewal; the app keeps what it has (503).
var errSocketPending = errors.New("secret socket renewal pending")

// syncSecretSocket opens, keeps or replaces task key's endpoint after a
// Step. Failures are logged and retried by the next pass; the container
// itself does not depend on its socket.
func (r *Runtime) syncSecretSocket(ctx context.Context, key string, request control.AppBindingRequest, generation uint64) {
	if r.workload == nil {
		return
	}
	anchor, ok, err := r.workload.SecretSocketAnchor(ctx, key)
	if err != nil || !ok {
		r.closeSecretSocket(key, "container not running")
		if err != nil {
			logsub.Warnf(logsub.Vault, "secret socket %s: %v", key, err)
		}
		return
	}
	r.secretSockets.mu.Lock()
	current := r.secretSockets.open[key]
	r.secretSockets.mu.Unlock()
	if current != nil && current.native == anchor.NativeID && current.pid == anchor.PID {
		if current.request.Task != request.Task || current.request.Digest != request.Digest {
			// Same container, renewed approval: the open watch reads the
			// new values and sends what changed.
			r.secretSockets.mu.Lock()
			current.request, current.generation = request, generation
			r.secretSockets.mu.Unlock()
			current.endpoint.Publish(sfev.Event{Kind: sfev.Changed})
		}
		return
	}
	r.closeSecretSocket(key, "container replaced")
	process, err := peercred.Open(anchor.PID)
	if err != nil {
		logsub.Warnf(logsub.Vault, "secret socket %s: pin init process: %v", key, err)
		return
	}
	// The PID is this container's only if the engine still names it now.
	again, ok, err := r.workload.SecretSocketAnchor(ctx, key)
	if err != nil || !ok || again != anchor || peercred.Alive(process.FD) != nil {
		_ = process.Close()
		logsub.Infof(logsub.Vault, "secret socket %s: container changed while pinning it", key)
		return
	}
	s := &secretSocket{anchor: process, native: anchor.NativeID, pid: anchor.PID, request: request, generation: generation, created: anchor.Created}
	endpoint, err := sfev.Open(sfev.Config{
		Name:   anchor.Name,
		Dir:    anchor.Dir,
		Anchor: process,
		UID:    process.UID,
		GID:    process.GID,
		Fetch: func(ctx context.Context) (sfev.Snapshot, error) {
			r.secretSockets.mu.Lock()
			current, generation := s.request, s.generation
			r.secretSockets.mu.Unlock()
			snap, err := r.secretSocketValues(ctx, current)
			if err == nil {
				r.recordServed(key, s.native, s.created, generation, snap.Values)
			}
			return snap, err
		},
	})
	if err != nil {
		_ = process.Close()
		logsub.Warnf(logsub.Vault, "secret socket %s: open: %v", key, err)
		return
	}
	s.endpoint = endpoint
	if v, err := r.Engine().Read(ctx, false); err == nil {
		s.readSet, s.denied = r.localSocketReadSet(v.State, request)
	}
	r.secretSockets.mu.Lock()
	if r.secretSockets.open == nil {
		r.secretSockets.open = map[string]*secretSocket{}
	}
	r.secretSockets.open[key] = s
	start := !r.secretSockets.running
	r.secretSockets.running = true
	r.secretSockets.mu.Unlock()
	logsub.Infof(logsub.Vault, "secret socket %s open: container %.12s, init pid %d", key, anchor.NativeID, anchor.PID)
	if start {
		go r.secretSocketLoop()
	}
}

// closeSecretSocket ends key's endpoint (closing event to an open watch).
func (r *Runtime) closeSecretSocket(key, reason string) {
	r.secretSockets.mu.Lock()
	s := r.secretSockets.open[key]
	delete(r.secretSockets.open, key)
	r.secretSockets.mu.Unlock()
	if s == nil {
		return
	}
	_ = s.endpoint.Close()
	_ = s.anchor.Close()
	logsub.Infof(logsub.Vault, "secret socket %s closed: %s", key, reason)
}

// secretSocketTasks names the tasks this server may still run: its live
// claims and the task steps of executions in progress, whatever their stage.
// A same-container update (aliases, an sfev-only secret change) has no
// Applied result for a while; its socket must stay open meanwhile.
func secretSocketTasks(apps control.Apps, owner [32]byte) map[string]bool {
	keep := map[string]bool{}
	for _, app := range apps.Records() {
		if inventory, exists := apps.Inventory(app.Tenant, app.App); exists {
			for _, claim := range inventory.ReadClaims() {
				if claim.Step.Kind == "task" && claim.Step.Owner == owner && !claim.Removed {
					keep[claim.Step.Key] = true
				}
			}
		}
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok || e.Status() == "Closed" {
			continue
		}
		for _, step := range e.Steps() {
			if step.Kind == "task" && step.Owner == owner {
				keep[step.Key] = true
			}
			if stage, _ := e.Stage(step.Key); stage.Held() && stage.Previous.Step.Kind == "task" && stage.Previous.Step.Owner == owner {
				keep[stage.Previous.Step.Key] = true
			}
		}
	}
	return keep
}

// retainSecretSockets closes the endpoints of tasks this server no longer
// runs. A stopped container's endpoint closes when its task is next synced
// or closed (closeTaskInputs).
func (r *Runtime) retainSecretSockets(keep map[string]bool) {
	r.secretSockets.mu.Lock()
	var gone []string
	for key := range r.secretSockets.open {
		if !keep[key] {
			gone = append(gone, key)
		}
	}
	for key := range r.secretSockets.served {
		if !keep[key] {
			delete(r.secretSockets.served, key)
		}
	}
	r.secretSockets.mu.Unlock()
	for _, key := range gone {
		r.closeSecretSocket(key, "task no longer runs here")
	}
}

// closeSecretSockets ends every endpoint (sfcd stopping).
func (r *Runtime) closeSecretSockets() {
	r.secretSockets.mu.Lock()
	keys := make([]string, 0, len(r.secretSockets.open))
	for key := range r.secretSockets.open {
		keys = append(keys, key)
	}
	r.secretSockets.mu.Unlock()
	for _, key := range keys {
		r.closeSecretSocket(key, "sfcd stopping")
	}
}

// secretSocketLoop wakes on Raft applies, not on a timer: an endpoint hears
// Changed when its replica's socket read-set moved (a renewal, a new holder
// receipt) and Revoked when the approval no longer holds. Bursts of applies
// are coalesced; no value is read here.
func (r *Runtime) secretSocketLoop() {
	for {
		changed := r.Engine().Changes()
		select {
		case <-r.ctx.Done():
			r.closeSecretSockets()
			return
		case <-changed:
		}
		coalesce := time.NewTimer(200 * time.Millisecond)
		select {
		case <-r.ctx.Done():
			coalesce.Stop()
			r.closeSecretSockets()
			return
		case <-coalesce.C:
		}
		v, err := r.Engine().Read(r.ctx, false)
		if err != nil {
			continue
		}
		r.secretSockets.mu.Lock()
		open := make(map[string]*secretSocket, len(r.secretSockets.open))
		requests := make(map[string]control.AppBindingRequest, len(r.secretSockets.open))
		for key, s := range r.secretSockets.open {
			open[key], requests[key] = s, s.request
		}
		r.secretSockets.mu.Unlock()
		for key, s := range open {
			if err := peercred.Alive(s.anchor.FD); err != nil {
				// Ask the engine before closing: a lab redeploy closed a
				// running container's socket here once. Keep it while the
				// engine still names the same running process, and say so.
				if again, ok, aerr := r.workload.SecretSocketAnchor(r.ctx, key); aerr == nil && ok && again.NativeID == s.native && again.PID == s.pid {
					if !s.anchorDoubt {
						s.anchorDoubt = true
						_, statErr := os.Stat(fmt.Sprintf("/proc/%d", s.pid))
						logsub.Warnf(logsub.Vault, "secret socket %s: init process %d reads as ended (%v, /proc: %v) but the engine still runs it; socket kept", key, s.pid, err, statErr)
					}
					continue
				}
				r.closeSecretSocket(key, "container stopped")
				continue
			}
			readSet, denied := r.localSocketReadSet(v.State, requests[key])
			switch {
			case denied && !s.denied:
				s.endpoint.Publish(sfev.Event{Kind: sfev.Revoked, Reason: "approval withdrawn"})
			case !denied && readSet != s.readSet:
				s.endpoint.Publish(sfev.Event{Kind: sfev.Changed})
			}
			s.readSet, s.denied = readSet, denied
		}
	}
}

// localSocketReadSet is the socket read-set this replica would permit now.
// denied is true only for a refusal that is not a pending renewal.
func (r *Runtime) localSocketReadSet(s state.State, request control.AppBindingRequest) ([32]byte, bool) {
	request.At = time.Now().Unix()
	permit, err := r.controlPolicy.AppBindingPermit(s, r.commandIdentity().Public, request)
	if err == nil {
		if permit.SocketReadSet == ([32]byte{}) {
			return [32]byte{}, !r.controlPolicy.AppSocketRevisionChanged(s, request) && !r.controlPolicy.AppSocketSuperseded(s, request)
		}
		return permit.SocketReadSet, false
	}
	if r.controlPolicy.AppBindingRevisionChanged(s, request) || r.controlPolicy.AppSocketSuperseded(s, request) {
		return [32]byte{}, false
	}
	return [32]byte{}, errors.Is(err, access.ErrDenied)
}

// secretSocketValues is one endpoint's Fetch: a fresh owner-only quorum
// permit, the holder reads of its socket grants, a final permit check, and
// the merged values in source order (a later source's key wins).
func (r *Runtime) secretSocketValues(ctx context.Context, request control.AppBindingRequest) (sfev.Snapshot, error) {
	request.At = time.Now().Unix()
	permit, err := r.appInputPermit(ctx, request)
	if err != nil {
		return sfev.Snapshot{}, r.secretSocketRefusal(ctx, request, err)
	}
	// The permit's command may not be applied here yet; the read set
	// below must be judged on a view that includes it.
	v, err := r.Engine().ReadAtLeast(ctx, permit.CommandIndex)
	if err != nil {
		return sfev.Snapshot{}, err
	}
	if permit.SocketReadSet == ([32]byte{}) {
		if r.controlPolicy.AppSocketRevisionChanged(v.State, request) || r.controlPolicy.AppSocketSuperseded(v.State, request) {
			return sfev.Snapshot{}, errSocketPending
		}
		return sfev.Snapshot{}, sfev.ErrDenied
	}
	reads, err := r.controlPolicy.AppSocketReads(v.State, r.commandIdentity().Public, request, permit)
	if err != nil {
		return sfev.Snapshot{}, fmt.Errorf("local socket read set at index %d (permit %d): %w", v.State.Index(), permit.CommandIndex, err)
	}
	values := map[string][]byte{}
	defer func() {
		for _, data := range values {
			clear(data)
		}
	}()
	total := 0
	for _, read := range reads {
		var fetched []secrets.Fetched
		for _, leaf := range read.Plan.Leaves {
			profile, ok := leafProvider(read.Profiles, leaf)
			if !ok {
				return sfev.Snapshot{}, secrets.ErrProvider
			}
			q := control.AppInputFetch{Schema: 1, Consumer: r.commandIdentity().Public, Binding: request, ReadSet: permit.SocketReadSet, MinimumIndex: permit.CommandIndex, Realm: read.Realm, Secret: leaf.Secret}
			value, err := r.fetchAppInputLeaf(ctx, q, profile)
			if err != nil {
				clearFetched(fetched)
				return sfev.Snapshot{}, fmt.Errorf("read %s/%s: %w", read.Realm, leaf.Secret, err)
			}
			fetched = append(fetched, value)
		}
		merged, err := secrets.Merge(read.Plan, fetched, sfev.MaxValues)
		clearFetched(fetched)
		if err != nil {
			return sfev.Snapshot{}, errors.Join(sfev.ErrTooLarge, err)
		}
		for k, data := range merged.Values {
			if old, ok := values[k]; ok {
				total -= len(k) + len(old)
				clear(old)
			}
			values[k] = data
			total += len(k) + len(data)
		}
		if total > sfev.MaxValues {
			return sfev.Snapshot{}, sfev.ErrTooLarge
		}
	}
	request.At = time.Now().Unix()
	latest, err := r.appInputPermit(ctx, request)
	if err != nil {
		return sfev.Snapshot{}, r.secretSocketRefusal(ctx, request, err)
	}
	if latest.SocketReadSet != permit.SocketReadSet || latest.Task != permit.Task {
		return sfev.Snapshot{}, fmt.Errorf("socket permit changed during reads: %w", deployment.ErrInputs)
	}
	snap := sfev.Snapshot{Revision: socketRevision(permit.SocketReadSet), Values: make(map[string]string, len(values))}
	for k, data := range values {
		if !utf8.Valid(data) {
			// The socket speaks JSON strings; a binary value has no place
			// in it. Name only the key, never the value.
			return sfev.Snapshot{}, fmt.Errorf("secret key %q is not UTF-8 text: %w", k, sfev.ErrDenied)
		}
		snap.Values[k] = string(data)
	}
	return snap, nil
}

// secretSocketRefusal turns a refused permit into the socket's answer: a
// revision change waiting for its renewal keeps the connection (503); any
// other current refusal is a denial (403, and revocation of a watch).
func (r *Runtime) secretSocketRefusal(ctx context.Context, request control.AppBindingRequest, cause error) error {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return errors.Join(cause, err)
	}
	if r.controlPolicy.AppBindingRevisionChanged(v.State, request) || r.controlPolicy.AppSocketRevisionChanged(v.State, request) || r.controlPolicy.AppSocketSuperseded(v.State, request) {
		return errSocketPending
	}
	if _, err := r.controlPolicy.AppBindingPermit(v.State, r.commandIdentity().Public, request); errors.Is(err, access.ErrDenied) {
		return errors.Join(sfev.ErrDenied, cause)
	}
	return cause
}

// socketRevision names a socket read-set without exposing it.
func socketRevision(readSet [32]byte) string {
	sum := sha256.Sum256(append([]byte("sfc-secret-socket-revision-1\x00"), readSet[:]...))
	return hex.EncodeToString(sum[:16])
}

func clearFetched(values []secrets.Fetched) {
	for _, v := range values {
		for _, data := range v.Values {
			clear(data)
		}
	}
}

// secretSocketLogValues are task key's current sfev values, for masking its
// logs: the open endpoint's binding, else the task's current one.
func (r *Runtime) secretSocketLogValues(ctx context.Context, key string) (map[string][]byte, error) {
	r.secretSockets.mu.Lock()
	var request control.AppBindingRequest
	generation := uint64(0)
	var created time.Time
	open := false
	h := r.secretSockets.served[key]
	if s := r.secretSockets.open[key]; s != nil {
		request, generation, created, open = s.request, s.generation, s.created, true
		if h != nil && h.native != s.native {
			h = nil // an earlier container's, not yet replaced
		}
	}
	var served map[string]string
	first := uint64(0)
	if h != nil {
		served, first = maps.Clone(h.values), h.first
		if !open {
			created = h.created
		}
	}
	r.secretSockets.mu.Unlock()
	if h != nil && !socketHistoryComplete(created, first) {
		return nil, errSocketHistory
	}
	if request.Task.Key == "" {
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return nil, err
		}
		apps, err := r.controlPolicy.ReadApps(v.State)
		if err != nil {
			return nil, err
		}
		for _, app := range apps.Records() {
			e, ok := apps.Execution(app.Tenant, app.App)
			if !ok {
				continue
			}
			stage, ok := e.Stage(key)
			if !ok || stage.Result == nil {
				continue
			}
			ref := deployment.ObjectRef{Key: key, Generation: stage.Result.Generation, Revision: stage.Result.Revision}
			if b, ok := apps.Binding(ref); ok {
				request = control.AppBindingRequest{Task: ref, Digest: b.Digest()}
				if socket := b.Needs().Socket; socket != nil {
					generation = socket.Generation
				}
			}
		}
		if request.Task.Key == "" {
			return nil, deployment.ErrInputs
		}
	}
	// Renewed before this sfcd served it: what the container was given
	// earlier is unknown, so its logs cannot be masked.
	if h == nil && generation > 1 && !created.After(sfcdStarted) {
		if !open {
			if anchor, ok, err := r.workload.SecretSocketAnchor(ctx, key); err == nil && ok {
				created = anchor.Created
			}
		}
		if !created.After(sfcdStarted) {
			return nil, errSocketHistory
		}
	}
	snap, err := r.secretSocketValues(ctx, request)
	return socketLogValues(served, snap.Values, err)
}

// socketLogValues are the values to mask in a socket task's logs: what the
// app was last given (it still holds them) and what it would read now. While
// a renewal is pending only the former exist; with neither, logs are refused.
func socketLogValues(served, current map[string]string, currentErr error) (map[string][]byte, error) {
	if currentErr != nil && (len(served) == 0 || !errors.Is(currentErr, errSocketPending)) {
		return nil, currentErr
	}
	h := socketHistory{values: maps.Clone(served)}
	if h.values == nil {
		h.values = map[string]string{}
	}
	if currentErr == nil {
		h.add(1, current)
	}
	out := make(map[string][]byte, len(h.values))
	for k, v := range h.values {
		out[k] = []byte(v)
	}
	return out, nil
}
