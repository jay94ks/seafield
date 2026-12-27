// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/workload/membudget"
	"github.com/jay94ks/seafield/internal/workload/volumes"
	"maps"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

type ContainerSpec struct {
	Ports     []PublishedPort `json:",omitempty"`
	Writable  bool            `json:",omitempty"`
	TTY       bool            `json:",omitempty"`
	StdinOpen bool            `json:",omitempty"`
	// Init runs the engine's init as PID 1 (HostConfig.Init).
	Init             bool                           `json:",omitempty"`
	ResourceKeys     []lifecycle.IdentityTransition `json:",omitempty"`
	BridgeOwner      string                         `json:",omitempty"`
	Schema           uint8
	Node, Image      string
	Pull             bool
	Command, Env     []string
	Bridge           string
	BridgeGeneration uint64
	IPv4, IPv6       netip.Addr
	// Attachments are the Task's networks after the primary one above.
	Attachments     []TaskAttachment `json:",omitempty"`
	Memory, NanoCPU int64
	// MemoryReservation is the soft reservation (cgroup memory.low); 0 = none.
	MemoryReservation int64 `json:",omitempty"`
	Lifecycle         schema.Lifecycle
	Process           *Process      `json:",omitempty"`
	Inputs            *InputRef     `json:",omitempty"`
	Tmpfs             []Tmpfs       `json:",omitempty"`
	Volumes           []VolumeMount `json:",omitempty"`
	// RemoteVolumes are shared Volumes whose home is another server.
	RemoteVolumes []RemoteVolumeMount `json:",omitempty"`
	Readiness     *HTTPReadiness      `json:",omitempty"`
	Routes        []ContainerRoute    `json:",omitempty"`
	Resolver      *Resolver           `json:",omitempty"`
	Stop          *engine.StopPolicy  `json:",omitempty"`
	Logging       *LogPolicy          `json:",omitempty"`
	// ImageDigest is the digest (repo@sha256:…) this container was made
	// from when Image names a tag; ImageSource says it is this server's own
	// copy because the deploy could not resolve the tag (ImageSources).
	ImageDigest string `json:",omitempty"`
	ImageSource string `json:",omitempty"`
	// SecretSocket binds this container's sfev.sock directory at
	// SecretSocketTarget (secret_socket.go). The socket's approval is not
	// part of the spec: renewing it leaves the container as it is.
	SecretSocket bool `json:",omitempty"`
	// Created holds the settings the container was created with once a
	// same-generation update changed them in place (Z2, TaskRecipeSettings).
	// The native identity and the engine's own stop config stay those.
	Created *CreatedSettings `json:",omitempty"`
}

// CreatedSettings are a Task container's settings that change in place:
// resource limits (engine update), stop values (passed by sfcd when it
// stops the container), its readiness probe (run by sfcd), and its
// healthcheck and log rotation limits (engine running update, purpose 41).
// A nil Healthcheck or Logging was not recorded (a Created from before they
// changed in place): the spec's own value stands for it.
type CreatedSettings struct {
	Memory, NanoCPU   int64
	MemoryReservation int64                   `json:",omitempty"`
	Stop              *engine.StopPolicy      `json:",omitempty"`
	Readiness         *HTTPReadiness          `json:",omitempty"`
	Healthcheck       *container.HealthConfig `json:",omitempty"`
	Logging           *LogPolicy              `json:",omitempty"`
}

// Settings are s's current in-place settings.
func (s ContainerSpec) Settings() CreatedSettings {
	c := CreatedSettings{Memory: s.Memory, MemoryReservation: s.MemoryReservation, NanoCPU: s.NanoCPU, Stop: s.Stop, Readiness: s.Readiness, Logging: s.Logging.Clone()}
	if s.Process != nil {
		c.Healthcheck = cloneHealth(s.Process.Healthcheck)
	}
	return c
}

// withSettings is s with c's settings; a nil Healthcheck or Logging keeps
// s's own.
func (s ContainerSpec) withSettings(c CreatedSettings) ContainerSpec {
	s.Memory, s.MemoryReservation, s.NanoCPU, s.Stop, s.Readiness = c.Memory, c.MemoryReservation, c.NanoCPU, c.Stop, c.Readiness
	if c.Healthcheck != nil && s.Process != nil {
		p := *s.Process
		p.Healthcheck = cloneHealth(c.Healthcheck)
		s.Process = &p
	}
	if c.Logging != nil {
		s.Logging = c.Logging.Clone()
	}
	return s
}

// creation is s as the container was created: its in-place settings back to
// Created. Without Created it is s.
func (s ContainerSpec) creation() ContainerSpec {
	if s.Created == nil {
		return s
	}
	c := s.withSettings(*s.Created)
	c.Created = nil
	return c
}

// WithSettings is s with new in-place settings, keeping what it was
// created with in Created.
func (s ContainerSpec) WithSettings(next CreatedSettings) ContainerSpec {
	current := s.Settings()
	if s.Created == nil {
		s.Created = &current
	} else if s.Created.Healthcheck == nil || s.Created.Logging == nil {
		// A Created from before healthcheck and logging changed in place
		// (#1560) did not record them; they never changed since, so s's own
		// values are still the creation ones. Record them before next
		// replaces them, or the native identity would follow next.
		c := *s.Created
		if c.Healthcheck == nil {
			c.Healthcheck = current.Healthcheck
		}
		if c.Logging == nil {
			c.Logging = current.Logging
		}
		s.Created = &c
	}
	created := s.Created
	s = s.withSettings(next)
	if reflect.DeepEqual(s.Settings(), s.withSettings(*created).Settings()) {
		s.Created = nil
	}
	return s
}

// ImageSources: the registry could not be reached, or it no longer has the
// tag; the container was made from this server's last copy of it.
var ImageSources = []string{"registry-unreachable", "registry-missing"}

// Root: the container runs in root mode (Process.Root).
func (s ContainerSpec) Root() bool { return s.Process != nil && s.Process.Root }

// capDrop and securityOpt are what the engine gets: everything dropped and
// no-new-privileges, or in root mode RootCapDrop and nothing.
func (s ContainerSpec) capDrop() []string {
	if s.Root() {
		return slices.Clone(RootCapDrop)
	}
	return []string{"ALL"}
}
func (s ContainerSpec) securityOpt() []string {
	if s.Root() {
		return nil
	}
	return []string{"no-new-privileges"}
}

// privilegesMatch: the native container has exactly the spec's
// capabilities and security options.
func (s ContainerSpec) privilegesMatch(h *container.HostConfig) bool {
	if len(h.CapAdd) != 0 || !sameCaps(h.CapDrop, s.capDrop()) {
		return false
	}
	if s.Root() {
		return len(h.SecurityOpt) == 0
	}
	return len(h.SecurityOpt) == 1 && (h.SecurityOpt[0] == "no-new-privileges" || h.SecurityOpt[0] == "no-new-privileges:true")
}

// sameCaps compares capability lists the way the engine stores them: it
// keeps "ALL" but writes every named capability as CAP_<NAME> (MKNOD is
// inspected as CAP_MKNOD), in any order.
func sameCaps(got, want []string) bool {
	norm := func(list []string) []string {
		out := make([]string, len(list))
		for i, c := range list {
			c = strings.ToUpper(c)
			if c != "ALL" && !strings.HasPrefix(c, "CAP_") {
				c = "CAP_" + c
			}
			out[i] = c
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(norm(got), norm(want))
}

// RunImage is the reference the container is made from: ImageDigest when
// Image names a tag, else Image itself.
func (s ContainerSpec) RunImage() string {
	if s.ImageDigest != "" {
		return s.ImageDigest
	}
	return s.Image
}

// validRunImage accepts a digested image alone, or a tag with the digest of
// the same repository.
func validRunImage(image, digest string) bool {
	r, err := reference.ParseAnyReference(image)
	if err != nil {
		return false
	}
	if digest == "" {
		_, ok := r.(reference.Digested)
		return ok
	}
	tagged, ok := r.(reference.Named)
	pinned, err := reference.ParseNormalizedNamed(digest)
	if !ok || err != nil {
		return false
	}
	if _, ok = pinned.(reference.Digested); !ok {
		return false
	}
	return tagged.Name() == pinned.Name()
}

func DecodeContainer(value string) (ContainerSpec, error) {
	s, err := schema.Decode[ContainerSpec]([]byte(value))
	if err != nil || s.Schema != 1 || s.Node == "" || s.Bridge == "" || s.BridgeGeneration == 0 || s.Memory != 0 && s.Memory < 16<<20 || s.Memory < 0 || s.MemoryReservation < 0 || s.MemoryReservation != 0 && s.Memory != 0 && s.MemoryReservation > s.Memory || s.NanoCPU < 0 || s.Process == nil && len(s.Command) == 0 || len(s.Command) > 128 || len(s.Env) > 128 || !s.Lifecycle.Valid() {
		return s, ErrPlacement
	}
	if s.Process != nil && (s.Command != nil || s.Env != nil || s.Process.Validate() != nil) {
		return s, ErrPlacement
	}
	if ValidatePublishedPorts(s.Ports) != nil {
		return s, ErrPublishedPorts
	}
	if s.Logging != nil && s.Logging.Validate() != nil {
		return s, ErrLogPolicy
	}
	if s.ImageSource != "" && (s.ImageDigest == "" || !slices.Contains(ImageSources, s.ImageSource)) || s.ImageDigest != "" && (len(s.ImageDigest) > 1024 || !strings.Contains(s.ImageDigest, "@sha256:")) {
		return s, ErrPlacement
	}
	if s.Stop != nil && (s.Process == nil || s.Stop.Validate() != nil) {
		return s, engine.ErrStopPolicy
	}
	if c := s.Created; c != nil && (c.Memory < 0 || c.Memory != 0 && c.Memory < 16<<20 || c.MemoryReservation < 0 || c.NanoCPU < 0 || c.Stop != nil && (s.Process == nil || c.Stop.Validate() != nil) || c.Healthcheck != nil && (s.Process == nil || ValidateHealthcheck(c.Healthcheck) != nil || len(c.Healthcheck.Test) == 0) || c.Logging != nil && c.Logging.Validate() != nil) {
		return s, ErrPlacement
	}
	if _, err = engine.StopPolicyFromSpec(value); err != nil {
		return s, err
	}
	if len(s.Tmpfs) > 0 && (s.Process == nil || ValidateTmpfs(s.Tmpfs, s.Memory, nil) != nil) {
		return s, ErrPlacement
	}
	if s.Inputs != nil && (s.Process == nil || !strings.HasPrefix(s.Inputs.Key, "workload/inputs/") || len(s.Inputs.Key) > 512 || strings.ContainsRune(s.Inputs.Key, 0) || s.Inputs.Generation == 0 || s.Inputs.Binding == ([32]byte{})) {
		return s, ErrPlacement
	}
	if !s.validBridgeOwner() || validateVolumeMounts(s) != nil || validateRemoteVolumes(s) != nil {
		return s, ErrVolumeMount
	}
	if s.SecretSocket && (s.Process == nil || !slices.Contains(s.Process.Env, SecretSocketEnv+"="+SecretSocketPath)) {
		return s, ErrPlacement
	}
	if s.Readiness != nil && (s.Process == nil || !s.Readiness.Valid()) {
		return s, ErrProcess
	}
	if validateContainerRoutes(s, nil) != nil {
		return s, ErrPlacement
	}
	if s.Resolver != nil && s.Resolver.Validate() != nil {
		return s, ErrPlacement
	}
	// A mutable tag cannot silently change the executable on another node or
	// after restart. An image ID or repository digest is explicit Desired; a
	// tag is allowed only with the digest of the same repository it was
	// resolved to (ImageDigest), which is what the container is made from.
	if !validRunImage(s.Image, s.ImageDigest) {
		return s, ErrPlacement
	}
	if !s.validAttachments() {
		return s, ErrPlacement
	}
	for _, v := range append(append([]string(nil), s.Command...), s.Env...) {
		if strings.ContainsRune(v, 0) {
			return s, ErrPlacement
		}
	}
	return s, nil
}

type DockerDriver struct {
	Engine         *engine.Client
	Network        BridgeProvider
	Inputs         InputProvider
	Volumes        *volumes.Activations
	Remote         RemoteVolumes  // nil: tasks with remote Volumes are refused
	Sockets        *SecretSockets // nil: tasks with a secret socket are refused
	Authority      TaskAuthority
	ImageAuthority TaskImageAuthority
	// RootAllowed is this server's node.yaml containers.root. nil: no root
	// mode here. It is checked before every Create and Start of a
	// root-mode Task, whatever the cluster sent.
	RootAllowed func(tenant string) bool
	// These belong to one Manager.Step invocation; never shared across actors.
	startCheckpoint *reconcile.EffectCheckpoint
	saveStart       func([]byte) error
	// previous is the Applied resource a same-generation Apply changes in
	// place (only its extra network attachments or its in-place settings
	// differ), else nil.
	previous *reconcile.Resource
	// UpdateRunning changes a running container's healthcheck and log
	// rotation limits in place. nil: Engine.UpdateRunning (sfed purpose 41).
	UpdateRunning func(context.Context, string, engine.RunningUpdate) (engine.RunningUpdateResult, error)
	// SoftMemory gives a new container with a memory limit its soft limits
	// (memory.high, swap allowance). nil, or false: none, the container
	// is made as before. Set by the Runtime once the cluster has the
	// workload-memory-budget feature.
	SoftMemory func(limit, reservation uint64) (membudget.Soft, bool)
	// softHeld is, under softMu, when a container whose soft limits failed
	// to change may be tried again.
	soft *softHold
}

// softHold is shared by the copies of a DockerDriver.
type softHold struct {
	mu   sync.Mutex
	held map[string]time.Time
}

// TaskAuthority checks current app admission immediately before a new Create
// or stopped Start. Running observation and original Remove do not use it.
type TaskAuthority func(context.Context, string, reconcile.Operation) error

// TaskImageAuthority obtains fresh, original Task-scoped pull input before even
// a cached image is inspected. Credentials are never saved in the journal.
type TaskImageAuthority func(context.Context, string, reconcile.Operation) (engine.RegistryAuth, error)

type BridgeProvider interface {
	Acquire(context.Context, string, string, uint64) (network.BridgeLease, error)
	InspectConsumer(context.Context, string, string, uint64) (network.BridgeLease, error)
	ReturnConsumer(string, string, uint64) error
}

func (d *DockerDriver) parameters(key string, op reconcile.Operation) (ContainerSpec, engine.Identity, error) {
	s, err := DecodeContainer(op.Target.Spec)
	if err != nil || d.Engine == nil || d.Network == nil || !d.attachmentOwners(s) || s.Node != d.Engine.Owner || s.Inputs != nil && s.Inputs.Generation != op.Target.Generation {
		return s, engine.Identity{}, engine.ErrOwnership
	}
	if len(s.Volumes) > 0 {
		if d.Volumes == nil || !d.Volumes.UsesClient(d.Engine) {
			return s, engine.Identity{}, ErrVolumeMount
		}
		if _, err = volumeReferences(s, key, op); err != nil {
			return s, engine.Identity{}, err
		}
	}
	if len(s.RemoteVolumes) > 0 && d.Remote == nil {
		return s, engine.Identity{}, ErrVolumeMount
	}
	if s.SecretSocket && d.Sockets == nil {
		return s, engine.Identity{}, ErrSecretSocket
	}
	id, err := d.Engine.Identity("container", key, TaskIdentityResource(op.Target))
	return s, id, err
}

// rootGate refuses a root-mode Task this server's node.yaml does not
// allow for its tenant (devel/design/root-containers.md, absolute rule).
func (d *DockerDriver) rootGate(key string, s ContainerSpec) error {
	if !s.Root() {
		return nil
	}
	if d.RootAllowed == nil || !d.RootAllowed(TaskTenant(key)) {
		return ErrRootNotAllowed
	}
	return nil
}

// TaskTenant is the tenant of a Task key (workload/task/<tenant>/…), or "".
func TaskTenant(key string) string {
	rest, ok := strings.CutPrefix(key, "workload/task/")
	if !ok {
		return ""
	}
	tenant, _, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	return tenant
}

func containerConsumer(id engine.Identity) string { return "workload/" + id.Name }

func (d *DockerDriver) attachmentOwners(s ContainerSpec) bool {
	for _, a := range s.Networks() {
		if d.bridgeManager(s, a.BridgeOwner) == nil {
			return false
		}
	}
	return true
}

func (d *DockerDriver) options(ctx context.Context, s ContainerSpec, id engine.Identity, key string, generation uint64) (client.ContainerCreateOptions, error) {
	leases, err := d.acquireNetworks(ctx, s, id)
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	endpoints := map[string]*dockernet.EndpointSettings{}
	for i, a := range s.Networks() {
		for _, address := range []netip.Addr{a.IPv4, a.IPv6} {
			if address.IsValid() && !allowedTaskAddress(address, leases[i].Spec) {
				return client.ContainerCreateOptions{}, network.ErrPolicy
			}
		}
		ipam := &dockernet.EndpointIPAMConfig{}
		if a.IPv4.IsValid() {
			ipam.IPv4Address = a.IPv4
		}
		if a.IPv6.IsValid() {
			ipam.IPv6Address = a.IPv6
		}
		// The engine creates every endpoint before the first Start, so the
		// process never runs with only some of its networks.
		endpoints[leases[i].NetworkID] = &dockernet.EndpointSettings{IPAMConfig: ipam}
	}
	if err = ValidateContainerRoutes(s, bridgeSpecs(leases)...); err != nil {
		return client.ContainerCreateOptions{}, err
	}
	l := leases[0]
	config := &container.Config{Image: s.RunImage(), Cmd: s.Command, Env: s.Env, Labels: id.Labels}
	if s.Process != nil {
		config, err = s.Process.ContainerConfig(id.Labels)
		if err != nil {
			return client.ContainerCreateOptions{}, err
		}
	}
	if s.Stop != nil {
		grace := s.Stop.GraceSeconds
		config.StopTimeout = &grace
	}
	inputs, err := d.inputLease(ctx, s, id, key, generation, "acquire")
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	config.Env, err = inputEnvironment(ctx, config.Env, inputs.Files)
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	var targets []string
	for _, v := range s.Volumes {
		targets = append(targets, v.Target)
	}
	for _, f := range inputs.Files {
		if f.Kind == "env" {
			continue
		}
		for _, target := range targets {
			if OverlappingMounts(target, f.Target) {
				return client.ContainerCreateOptions{}, ErrVolumeMount
			}
		}
		targets = append(targets, f.Target)
	}
	if ValidateTmpfs(s.Tmpfs, s.Memory, targets) != nil {
		return client.ContainerCreateOptions{}, ErrTmpfs
	}
	volumeMounts, err := d.specMounts(s)
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	mounts := append(inputMounts(inputs.Files), volumeMounts...)
	exposed, published, err := nativePublishedPorts(s.Ports)
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	config.ExposedPorts = exposed
	config.Tty, config.OpenStdin = s.TTY, s.StdinOpen
	host := &container.HostConfig{Mounts: mounts, Tmpfs: tmpfsMounts(s.Tmpfs), NetworkMode: container.NetworkMode(l.NetworkID), ReadonlyRootfs: !s.Writable, RestartPolicy: container.RestartPolicy{Name: "no"}, Init: initFlag(s.Init), CapDrop: s.capDrop(), SecurityOpt: s.securityOpt(), Resources: container.Resources{Memory: s.Memory, MemoryReservation: s.MemoryReservation, NanoCPUs: s.NanoCPU}}
	host.PortBindings = published
	if soft, ok := d.softMemory(s.Memory, s.MemoryReservation); ok {
		// Every workload, limited or not, runs in the workloads slice, whose
		// own memory.high is the node's budget: this is what keeps an
		// unlimited container out of the system reserve.
		host.CgroupParent = WorkloadsSlice
		if s.Memory > 0 {
			config.Labels = withSoftLabels(config.Labels, soft)
			// The hard swap bound is the API's: memory plus the allowance.
			host.MemorySwap = s.Memory + int64(soft.Swap)
		}
	}
	if s.Logging != nil {
		if err := s.Logging.Validate(); err != nil {
			return client.ContainerCreateOptions{}, err
		}
		host.LogConfig = s.Logging.Native()
	}
	if s.Resolver != nil {
		host.DNS = slices.Clone(s.Resolver.Servers)
		host.DNSSearch = slices.Clone(s.Resolver.Search)
	}
	return client.ContainerCreateOptions{Name: id.Name, Config: config, HostConfig: host, NetworkingConfig: &dockernet.NetworkingConfig{EndpointsConfig: endpoints}}, nil
}

func (d *DockerDriver) matchContainer(ctx context.Context, got container.InspectResponse, s ContainerSpec, id engine.Identity, leases []network.BridgeLease, files []InputFile) bool {
	if got.HostConfig != nil {
		noteReservationIgnored(id.Name, got.HostConfig.MemoryReservation, s.MemoryReservation)
	}
	volumeMounts, err := d.specMounts(s)
	if err != nil {
		return false
	}
	networks := s.Networks()
	if len(leases) != len(networks) {
		return false
	}
	networkID := leases[0].NetworkID
	image, command, env := s.RunImage(), s.Command, s.Env
	if s.Process != nil {
		image, command, env = s.Process.ImageID, s.Process.Command, s.Process.Env
		env, err = inputEnvironment(ctx, env, files)
		if err != nil {
			return false
		}
		if got.Config == nil || got.HostConfig == nil || got.Image != image || got.Config.User != s.Process.User || got.Config.WorkingDir != s.Process.WorkingDir || !slices.Equal(got.Config.Entrypoint, s.Process.Entrypoint) || !slices.Equal(got.Config.Cmd, command) || !slices.Equal(got.Config.Env, env) || !reflect.DeepEqual(got.Config.Healthcheck, s.Process.Healthcheck) || got.Config.StopSignal != s.Process.StopSignal || !s.privilegesMatch(got.HostConfig) {
			return false
		}
	} else if got.Config != nil && (!reflect.DeepEqual(got.Config.Cmd, command) || !reflect.DeepEqual(got.Config.Env, env)) {
		return false
	}
	if got.Config == nil || got.HostConfig == nil || got.State == nil || got.NetworkSettings == nil || !id.Matches(got.Name, got.Config.Labels) || got.ID == "" || got.Config.Image != image || got.HostConfig.Memory != s.Memory || !reservationSettled(got.HostConfig.MemoryReservation, s.MemoryReservation) || got.HostConfig.NanoCPUs != s.NanoCPU || got.HostConfig.ReadonlyRootfs == s.Writable || got.Config.Tty != s.TTY || got.Config.OpenStdin != s.StdinOpen || hostInit(got.HostConfig) != s.Init || got.HostConfig.Privileged || got.HostConfig.NetworkMode != container.NetworkMode(networkID) || len(got.HostConfig.Binds) != 0 || !matchResolvedTaskMounts(got, files, len(s.Volumes)+len(s.RemoteVolumes), volumeMounts) || !matchTmpfs(got, s.Tmpfs) {
		return false
	}
	if !matchPublishedPorts(s.Ports, got) {
		return false
	}
	if !s.Logging.Matches(got.HostConfig.LogConfig) {
		return false
	}
	raw, _ := json.Marshal(s)
	if _, err = engine.MatchStopPolicy(string(raw), got.Config); err != nil {
		return false
	}
	if got.HostConfig.RestartPolicy.Name != "" && got.HostConfig.RestartPolicy.Name != "no" || got.HostConfig.RestartPolicy.MaximumRetryCount != 0 || got.HostConfig.AutoRemove {
		return false
	}
	if len(got.NetworkSettings.Networks) != len(networks) {
		return false
	}
	if s.Resolver != nil && (!slices.Equal(got.HostConfig.DNS, s.Resolver.Servers) || !slices.Equal(got.HostConfig.DNSSearch, s.Resolver.Search)) {
		return false
	}
	for i, a := range networks {
		e := taskEndpoint(got.NetworkSettings, leases[i])
		if e == nil || e.IPAMConfig == nil || e.NetworkID != "" && e.NetworkID != leases[i].NetworkID || got.State.Running && e.NetworkID != leases[i].NetworkID {
			return false
		}
		if e.IPAMConfig.IPv4Address != a.IPv4 || e.IPAMConfig.IPv6Address != a.IPv6 || got.State.Running && (a.IPv4.IsValid() && e.IPAddress != a.IPv4 || a.IPv6.IsValid() && e.GlobalIPv6Address != a.IPv6) {
			return false
		}
	}
	return true
}

func (d *DockerDriver) dependency(ctx context.Context, s ContainerSpec, id engine.Identity) ([]network.BridgeLease, error) {
	return d.acquireNetworks(ctx, s, id)
}

func (d *DockerDriver) Execute(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	s, id, err := d.parameters(key, op)
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	_, err = d.Engine.ContainerInspect(ctx, id.Name)
	if err != nil && !cerrdefs.IsNotFound(err) {
		return reconcile.EffectUnknown, err
	}
	if op.Kind == reconcile.Remove {
		// Normal removal needs the original durable receipt supplied by Journal.
		return reconcile.EffectUnknown, reconcile.ErrOperation
	}
	if op.Kind != reconcile.Apply {
		return reconcile.EffectUnknown, reconcile.ErrOperation
	}
	if cerrdefs.IsNotFound(err) {
		if rootErr := d.rootGate(key, s); rootErr != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, rootErr)
		}
		options, optionErr := d.options(ctx, s, id, key, op.Target.Generation)
		if optionErr != nil {
			// Execute alone knows create has not been called. Recover must not
			// infer this from a later absence after a persisted dispatch;
			// RecoverCheckpoint may, while no Start checkpoint exists.
			return d.beforeCreateFailed(ctx, s, id, key, op, optionErr)
		}
		var auth engine.RegistryAuth
		if d.ImageAuthority != nil {
			auth, err = d.ImageAuthority(ctx, key, op)
			if err != nil {
				return d.beforeCreateFailed(ctx, s, id, key, op, err)
			}
		} else if d.Authority != nil {
			if err = d.Authority(ctx, key, op); err != nil {
				return d.beforeCreateFailed(ctx, s, id, key, op, err)
			}
		}
		image, imageErr := d.Engine.ImageWithAuth(ctx, s.RunImage(), s.Pull, auth)
		if imageErr != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, imageErr)
		}
		var targets []string
		for _, m := range options.HostConfig.Mounts {
			targets = append(targets, m.Target)
		}
		for target := range options.HostConfig.Tmpfs {
			targets = append(targets, target)
		}
		if image.Config == nil || CheckImageMounts(image.Config.Volumes, targets) != nil || s.Process != nil && image.ID != s.Process.ImageID {
			return d.beforeCreateFailed(ctx, s, id, key, op, ErrProcess)
		}
		var secretTargets []string
		inputs, inputErr := d.inputLease(ctx, s, id, key, op.Target.Generation, "inspect")
		if inputErr != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, inputErr)
		}
		for _, f := range mountedInputFiles(inputs.Files) {
			secretTargets = append(secretTargets, f.Target)
		}
		if CheckSecretImageMounts(image.Config.Volumes, secretTargets) != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, ErrInputMount)
		}
		if err = ctx.Err(); err != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, err)
		}
		if d.Authority != nil {
			if err = d.Authority(ctx, key, op); err != nil {
				return d.beforeCreateFailed(ctx, s, id, key, op, err)
			}
		}
		// Remote Volumes are mounted here first; the engine's Mount answer
		// for the new container needs them.
		if err = d.holdRemote(ctx, s); err != nil {
			return d.beforeCreateFailed(ctx, s, id, key, op, err)
		}
		if len(s.Volumes) > 0 {
			refs, refErr := volumeReferences(s, key, op)
			if refErr != nil {
				return reconcile.EffectUnknown, refErr
			}
			if err = d.Volumes.PrepareCreateAll(ctx, refs); err != nil {
				return d.beforeCreateFailed(ctx, s, id, key, op, err)
			}
			if err = ctx.Err(); err != nil {
				return reconcile.EffectUnknown, err
			}
			if err = d.Volumes.CreateAll(ctx, refs, options); err != nil {
				return reconcile.EffectUnknown, err
			}
		} else {
			if _, err = d.Engine.ContainerCreate(ctx, options); err != nil {
				return reconcile.EffectUnknown, err
			}
		}
	}
	return d.Recover(ctx, key, op)
}

// Only the fresh Execute branch calls this, before ContainerCreate. No native
// container can use this attempt's dependency pin, so settle that dependency
// before publishing NotApplied. A failed return remains Unknown and keeps the
// original operation instead of forgetting an orphaned dependency.
func (d *DockerDriver) beforeCreateFailed(ctx context.Context, s ContainerSpec, id engine.Identity, key string, op reconcile.Operation, cause error) (reconcile.Outcome, error) {
	if len(s.Volumes) > 0 {
		if d.Volumes == nil {
			return reconcile.EffectUnknown, errors.Join(cause, ErrVolumeMount)
		}
		refs, err := volumeReferences(s, key, op)
		if err != nil {
			return reconcile.EffectUnknown, errors.Join(cause, err)
		}
		unprepared, err := d.Volumes.CreateUnpreparedAll(refs)
		if err == nil && unprepared {
			if _, err := d.releaseDependencies(ctx, s, id, key, op.Target.Generation); err != nil {
				return reconcile.EffectUnknown, errors.Join(cause, err)
			}
			return reconcile.EffectNotApplied, cause
		}
		prepared, err := d.preparedVolumes(s, key, op)
		if prepared || err != nil {
			return reconcile.EffectUnknown, errors.Join(cause, err)
		}
	}
	if _, err := d.releaseDependencies(ctx, s, id, key, op.Target.Generation); err != nil {
		return reconcile.EffectUnknown, errors.Join(cause, err)
	}
	return reconcile.EffectNotApplied, cause
}

func (d *DockerDriver) release(ctx context.Context, s ContainerSpec, id engine.Identity, key string, generation uint64) (reconcile.Outcome, error) {
	return d.releaseDependencies(ctx, s, id, key, generation)
}

func (d *DockerDriver) releaseDependencies(_ context.Context, s ContainerSpec, id engine.Identity, key string, generation uint64) (reconcile.Outcome, error) {
	consumer := containerConsumer(id)
	if err := d.returnNetworks(s, consumer); err != nil {
		return reconcile.EffectUnknown, err
	}
	if s.Inputs != nil {
		if d.Inputs == nil {
			return reconcile.EffectUnknown, ErrInputMount
		}
		if err := d.Inputs.ReturnInputs(*s.Inputs, consumer, key, generation); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if s.SecretSocket {
		if d.Sockets == nil {
			return reconcile.EffectUnknown, ErrSecretSocket
		}
		if err := d.Sockets.Remove(id.Name); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	return reconcile.EffectApplied, nil
}

func (d *DockerDriver) Recover(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	s, id, err := d.parameters(key, op)
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	got, err := d.Engine.ContainerInspect(ctx, id.Name)
	if cerrdefs.IsNotFound(err) {
		if op.Kind == reconcile.Remove {
			// Inspect found no container: its remote mounts may go.
			if e := d.releaseRemote(s); e != nil {
				return reconcile.EffectUnknown, e
			}
			if e := d.retireVolumes(ctx, s, key, op); e != nil {
				return reconcile.EffectUnknown, e
			}
			return d.release(ctx, s, id, key, op.Target.Generation)
		}
		if len(s.Volumes) > 0 {
			if d.Volumes == nil {
				return reconcile.EffectUnknown, ErrVolumeMount
			}
			refs, refErr := volumeReferences(s, key, op)
			if refErr != nil {
				return reconcile.EffectUnknown, refErr
			}
			unprepared, proofErr := d.Volumes.CreateUnpreparedAll(refs)
			if proofErr == nil && unprepared {
				if _, err := d.releaseDependencies(ctx, s, id, key, op.Target.Generation); err != nil {
					return reconcile.EffectUnknown, err
				}
				return reconcile.EffectNotApplied, nil
			}
			prepared, e := d.preparedVolumes(s, key, op)
			if e != nil {
				return reconcile.EffectUnknown, e
			}
			if prepared {
				return d.Execute(ctx, key, op)
			}
		}
		return reconcile.EffectUnknown, nil
	}
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	if op.Kind == reconcile.Apply {
		synced, syncErr := d.syncAttachments(ctx, s, id, op.Target, got.Container)
		if syncErr != nil {
			return reconcile.EffectUnknown, syncErr
		}
		if synced, syncErr = d.syncResources(ctx, s, id, op.Target, synced); syncErr != nil {
			return reconcile.EffectUnknown, syncErr
		}
		if synced, syncErr = d.syncRunning(ctx, s, id, op.Target, synced); syncErr != nil {
			return reconcile.EffectUnknown, syncErr
		}
		got.Container = synced
	}
	var l []network.BridgeLease
	exited := engine.ObserveContainerExit(got.Container.State) != nil
	if got.Container.State != nil && got.Container.State.Running || exited || op.Kind == reconcile.Remove {
		l, err = d.inspectNetworks(ctx, s, id)
	} else {
		l, err = d.dependency(ctx, s, id)
	}
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	mode := "inspect"
	if op.Kind == reconcile.Remove {
		mode = "retire"
	} else if got.Container.State != nil && !got.Container.State.Running && !exited {
		mode = "acquire"
	}
	inputs, inputErr := d.inputLease(ctx, s, id, key, op.Target.Generation, mode)
	if inputErr != nil {
		return reconcile.EffectUnknown, inputErr
	}
	if !d.matchContainer(ctx, got.Container, s, id, l, inputs.Files) {
		return reconcile.EffectUnknown, engine.ErrOwnership
	}
	if op.Kind == reconcile.Remove {
		return reconcile.EffectUnknown, nil
	}
	if err = d.bindRemote(s, got.Container.ID); err != nil {
		return reconcile.EffectUnknown, err
	}
	if got.Container.State.Running || exited {
		// Positive evidence that an earlier Start ran.
		startTries.Delete(got.Container.ID)
		if err = d.endRemoteStart(s); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if len(s.Volumes) == 0 {
		if err = d.startIdentity(op, got.Container.ID); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if !got.Container.State.Running && !exited && !engine.ContainerStartable(got.Container.State) && !engine.ContainerStartFailed(got.Container.State) {
		return reconcile.EffectUnknown, containerWait(got.Container.State.Paused, got.Container.State.Dead)
	}
	if !got.Container.State.Running && !exited {
		if err = d.rootGate(key, s); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if !got.Container.State.Running && !exited && d.Authority != nil {
		if err = d.Authority(ctx, key, op); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if !got.Container.State.Running && !exited {
		// Journaled before the Start; an unknown outcome stays recorded.
		if err = d.beginRemoteStart(s); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if len(s.Volumes) > 0 {
		refs, e := d.originalVolumes(s, key, op)
		if e != nil {
			return reconcile.EffectUnknown, e
		}
		if e = d.Volumes.ActivateAll(ctx, refs); e != nil {
			return reconcile.EffectUnknown, e
		}
		got, err = d.Engine.ContainerInspect(ctx, got.Container.ID)
		if err != nil {
			return reconcile.EffectUnknown, err
		}
		if !d.matchContainer(ctx, got.Container, s, id, l, inputs.Files) {
			return reconcile.EffectUnknown, engine.ErrOwnership
		}
	}
	if engine.ObserveContainerExit(got.Container.State) != nil {
		// The ORIGINAL Start has happened, even if it finished before an
		// inspect or its reply was lost. Default restart=no never runs it twice.
		// This settles Apply only; success/dependencies require signed exit0,
		// and all network/input/Volume pins remain until explicit retirement.
		return reconcile.EffectApplied, nil
	}
	if !got.Container.State.Running && len(s.Volumes) == 0 {
		// Only the fresh A2 call can sync this original Start witness. A
		// restored Created state cannot prove a previous Start did not run.
		// A witnessed Start the Engine refused before any run (it kept the
		// error, no start time) is that proof: the same Start goes again
		// under the same witness.
		again := engine.ContainerStartFailed(got.Container.State) && d.startCheckpoint != nil && d.startIdentity(op, got.Container.ID) == nil
		if !again && engine.ContainerStartable(got.Container.State) && d.startCheckpoint != nil && d.startIdentity(op, got.Container.ID) == nil {
			// The Engine shows the witnessed container as Created, never
			// started (no start time, no error, no exit code): that is the
			// proof that the Start did not run. The same Start goes again,
			// not before an interval that doubles with each attempt.
			if !startRetryDue(got.Container.ID) {
				return reconcile.EffectUnknown, reconcile.ErrPending
			}
			again = true
		}
		if !again {
			if err = d.dispatchStart(op, got.Container.ID); err != nil {
				return reconcile.EffectUnknown, err
			}
		}
		if err = ctx.Err(); err != nil {
			return reconcile.EffectUnknown, err
		}
		startTried(got.Container.ID, again)
		if err = d.Engine.ContainerStart(ctx, got.Container.ID); err != nil {
			return reconcile.EffectUnknown, err
		}
		got, err = d.Engine.ContainerInspect(ctx, got.Container.ID)
		if err != nil {
			return reconcile.EffectUnknown, err
		}
		if !d.matchContainer(ctx, got.Container, s, id, l, inputs.Files) {
			return reconcile.EffectUnknown, engine.ErrOwnership
		}
	}
	if got.Container.State.Running || engine.ObserveContainerExit(got.Container.State) != nil {
		startTries.Delete(got.Container.ID)
		if err = d.endRemoteStart(s); err != nil {
			return reconcile.EffectUnknown, err
		}
	}
	if !got.Container.State.Running && engine.ObserveContainerExit(got.Container.State) != nil {
		return reconcile.EffectApplied, nil
	}
	if !got.Container.State.Running {
		return reconcile.EffectUnknown, errors.New("container is not running after start")
	}
	ready, routeErr := containerRoutes(ctx, s, bridgeSpecs(l), got.Container, false)
	if routeErr != nil {
		return reconcile.EffectUnknown, routeErr
	}
	if !ready {
		if d.Authority != nil {
			if err = d.Authority(ctx, key, op); err != nil {
				return reconcile.EffectUnknown, err
			}
		}
		ready, routeErr = containerRoutes(ctx, s, bridgeSpecs(l), got.Container, true)
		if routeErr != nil || !ready {
			return reconcile.EffectUnknown, errors.Join(routeErr, engine.ErrOwnership)
		}
		fresh, e := d.Engine.ContainerInspect(ctx, got.Container.ID)
		if e != nil {
			return reconcile.EffectUnknown, e
		}
		if !d.matchContainer(ctx, fresh.Container, s, id, l, inputs.Files) || fresh.Container.State.Pid != got.Container.State.Pid || fresh.Container.NetworkSettings.SandboxID != got.Container.NetworkSettings.SandboxID || fresh.Container.NetworkSettings.SandboxKey != got.Container.NetworkSettings.SandboxKey {
			return reconcile.EffectUnknown, engine.ErrOwnership
		}
	}
	return reconcile.EffectApplied, nil
}

type Manager struct {
	controlMu sync.Mutex // serialize lifecycle effects with Desired/Step
	journal   *reconcile.Journal
	driver    *DockerDriver
	logs      LogReader
	// opened is when this process opened the manager; sent holds, under
	// controlMu, the requested controls whose Stop/Start this process sent
	// (checker_control.go orphanedSent).
	opened time.Time
	sent   map[string]bool
	// held is, under controlMu, the last reason logged for each sent
	// control that stays held (checker_control.go holdSent).
	held map[string]string
	// identities keeps NetworkIdentity answers (identity_cache.go).
	identities identityCache
}

func OpenManager(path string, c *engine.Client, n BridgeProvider) (*Manager, error) {
	return OpenManagerWithInputs(path, c, n, nil)
}
func OpenManagerWithInputs(path string, c *engine.Client, n BridgeProvider, inputs InputProvider) (*Manager, error) {
	return OpenManagerWithResources(path, c, n, inputs, nil)
}
func OpenManagerWithResources(path string, c *engine.Client, n BridgeProvider, inputs InputProvider, activation *volumes.Activations, authorities ...TaskAuthority) (*Manager, error) {
	if len(authorities) > 1 {
		return nil, ErrPlacement
	}
	if activation != nil && !activation.UsesClient(c) {
		return nil, ErrVolumeMount
	}
	j, err := reconcile.OpenJournal(path)
	if err != nil {
		return nil, err
	}
	driver := &DockerDriver{Engine: c, Network: n, Inputs: inputs, Volumes: activation}
	if len(authorities) == 1 {
		driver.Authority = authorities[0]
	}
	return &Manager{journal: j, driver: driver, opened: time.Now(), sent: map[string]bool{}}, nil
}

// OpenManagerWithImageAuthority wires managed Task auth at construction; no
// mutable global Engine auth or runtime setter is needed.
func OpenManagerWithImageAuthority(path string, c *engine.Client, n BridgeProvider, inputs InputProvider, activation *volumes.Activations, authority TaskAuthority, images TaskImageAuthority) (*Manager, error) {
	if authority == nil || images == nil {
		return nil, ErrPlacement
	}
	m, err := OpenManagerWithResources(path, c, n, inputs, activation, authority)
	if err != nil {
		return nil, err
	}
	m.driver.ImageAuthority = images
	return m, nil
}

// AttachSecretSockets is Runtime assembly, before the module loop runs any
// Step: the root of the per-container sfev.sock directories.
func (m *Manager) AttachSecretSockets(root string) error {
	if m.driver.Sockets != nil || !filepath.IsAbs(root) {
		return ErrPlacement
	}
	m.driver.Sockets = &SecretSockets{Root: filepath.Clean(root)}
	return nil
}

// AttachRemoteVolumes is Runtime assembly, before the module loop runs any
// Step: the runner journal of remote shared Volumes (remote.Mounts).
// AttachRootPolicy is Runtime assembly, before the module loop runs any
// Step: this server's node.yaml containers.root.
func (m *Manager) AttachRootPolicy(allowed func(tenant string) bool) error {
	if allowed == nil || m.driver.RootAllowed != nil {
		return ErrPlacement
	}
	m.driver.RootAllowed = allowed
	return nil
}

// AttachSoftMemory is Runtime assembly, before the module loop runs any
// Step: the soft memory limits of new containers (nil until the cluster has
// the workload-memory-budget feature).
func (m *Manager) AttachSoftMemory(soft func(limit, reservation uint64) (membudget.Soft, bool)) error {
	if soft == nil || m.driver.SoftMemory != nil {
		return ErrPlacement
	}
	m.driver.SoftMemory = soft
	m.driver.soft = &softHold{held: map[string]time.Time{}}
	return nil
}

func (m *Manager) AttachRemoteVolumes(r RemoteVolumes) error {
	if r == nil || m.driver.Remote != nil {
		return ErrPlacement
	}
	m.driver.Remote = r
	return nil
}
func (m *Manager) Desired(key string, revision, generation uint64, s *ContainerSpec, capacity int) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	d := reconcile.Desired{Revision: revision}
	if s == nil {
		d.Retiring = generation
	}
	if s != nil {
		if s.Inputs != nil && (m.driver.Inputs == nil || s.Inputs.Generation != generation) {
			return ErrInputMount
		}
		if len(s.Volumes) > 0 {
			if m.driver.Volumes == nil || m.driver.Engine == nil || s.Node != m.driver.Engine.Owner {
				return ErrVolumeMount
			}
			for _, v := range s.Volumes {
				if v.Consumer.Generation != generation {
					return ErrVolumeMount
				}
			}
		}
		b, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if _, err = DecodeContainer(string(b)); err != nil {
			return err
		}
		d.Resource = reconcile.Resource{Generation: generation, Spec: string(b), Present: true}
		if _, err = volumeReferences(*s, key, reconcile.Operation{ID: 1, Target: d.Resource}); err != nil {
			return err
		}
	}
	return m.journal.Desired(key, d, capacity)
}
func (m *Manager) Step(ctx context.Context, key string) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	before, err := m.journal.Read(key)
	if err != nil {
		return err
	}
	driver := *m.driver
	driver.startCheckpoint = before.Checkpoint
	if applied, next := before.State.Applied, before.State.Desired.Resource; inPlaceAttachments(applied, next) || inPlaceSettings(applied, next) {
		driver.previous = &applied
	}
	if err := m.journal.Step(ctx, key, &driver); err != nil {
		return err
	}
	r, err := m.journal.Read(key)
	if err != nil {
		return err
	}
	if r.State.Pending != nil || !r.State.Applied.Present || r.State.Applied != r.State.Desired.Resource {
		return nil
	}
	// Applied records the original creation/start. Maintenance keeps terminal
	// originals under restart=no and never dispatches another create.
	driver = *m.driver
	driver.startCheckpoint = r.Checkpoint
	outcome, err := driver.Recover(ctx, key, reconcile.Operation{ID: r.State.LastID, Kind: reconcile.Apply, Target: r.State.Applied, Phase: reconcile.Dispatched})
	if err != nil {
		return err
	}
	if outcome != reconcile.EffectApplied {
		return reconcile.ErrPending
	}
	return nil
}
func (m *Manager) View(key string) (reconcile.Record, error) { return m.journal.Read(key) }
func (m *Manager) Keys() []string                            { return m.journal.Keys() }
func (m *Manager) Gone(ctx context.Context, key string, revision, generation uint64) (bool, error) {
	r, err := m.journal.Read(key)
	if err != nil {
		return false, err
	}
	if generation == 0 || revision == 0 || r.State.GenerationFloor != generation || r.State.Desired.Revision < revision || r.State.Pending != nil || r.State.Applied.Present || r.State.Desired.Present || len(r.Consumers) != 0 {
		return false, nil
	}
	return m.driver.Engine.Gone(ctx, "container", key)
}
func (m *Manager) Inspect(ctx context.Context, key string) (string, error) {
	r, err := m.journal.Read(key)
	if err != nil {
		return "", err
	}
	if r.State.Pending != nil || !r.State.Applied.Present || r.State.Applied != r.State.Desired.Resource {
		return "", reconcile.ErrPending
	}
	status, err := m.Status(ctx, key)
	if err == nil && !status.Ready {
		err = errors.New("container is not ready")
	}
	return status.NativeID, err
}

type ContainerStatus struct {
	ProcessReady                     bool                   `json:",omitempty"`
	TaskFact                         *containerops.TaskFact `json:",omitempty"`
	LogDriver                        string                 `json:",omitempty"`
	NativeID                         string
	StartedAt                        string `json:",omitempty"`
	Startable                        bool   `json:",omitempty"`
	Running, HealthConfigured, Ready bool
	Health                           string
	HTTPConfigured, HTTPReady        bool                  `json:",omitempty"`
	Exit                             *engine.ContainerExit `json:",omitempty"`
}

// Running is an Engine process fact; Ready also requires that the process can
// execute. A paused container can retain a stale healthy healthcheck result.
func containerProcessReady(s *container.State) bool {
	return s != nil && s.Running && !s.Paused && !s.Restarting && !s.Dead
}

// Observe reads an original Applied object, including a draining consumer. It
// neither acquires new pins nor restarts a stopped container.
func (m *Manager) Observe(ctx context.Context, key string) (string, bool, error) {
	status, err := m.Status(ctx, key)
	return status.NativeID, status.Running, err
}

// Status verifies the original native identity and reads readiness without
// restarting the process, acquiring a new pin or exposing healthcheck output.
func (m *Manager) Status(ctx context.Context, key string) (ContainerStatus, error) {
	return m.status(ctx, key, true)
}

// NativeIdentity verifies the same original journal/spec, running native ID,
// input/Volume references and Bridge/routes as Status, without executing an
// application readiness probe. Infrastructure consumed by readiness (DNS in
// particular) must not recursively invoke that probe to admit its own client.
func (m *Manager) NativeIdentity(ctx context.Context, key string) (string, bool, error) {
	started := time.Now()
	status, err := m.status(ctx, key, false)
	if elapsed := time.Since(started); elapsed >= 200*time.Millisecond {
		logsub.Warnf(logsub.Engine, "native identity slow: elapsed=%s failed=%t", elapsed, err != nil)
	}
	return status.NativeID, status.Running, err
}

// NetworkIdentity proves the original container for an allocated endpoint.
// Mount identities still match the original spec, but Volume availability is
// not packet provenance. All workload/Volume consumers keep their full checks.
// It asks the engine which container is running for the task's
// applied generation. It always asks: a caller that proves something from the
// answer (an address may be released) must not rely on a remembered one.
func (m *Manager) NetworkIdentity(ctx context.Context, key string, generation uint64) (string, bool, error) {
	return m.identity(ctx, key, generation, false)
}

// CachedNetworkIdentity is NetworkIdentity for a question that only checks a
// querier (DNS). It may answer from the engine's answer of a moment ago, which
// the engine's events and a 5 s bound keep current (identity_cache.go).
func (m *Manager) CachedNetworkIdentity(ctx context.Context, key string, generation uint64) (string, bool, error) {
	return m.identity(ctx, key, generation, true)
}

func (m *Manager) identity(ctx context.Context, key string, generation uint64, cached bool) (string, bool, error) {
	if ctx == nil || generation == 0 {
		return "", false, ErrPlacement
	}
	before, err := m.journal.Read(key)
	if err != nil {
		return "", false, err
	}
	if before.State.Pending != nil || !before.State.Applied.Present || before.State.Applied.Generation != generation {
		return "", false, reconcile.ErrPending
	}
	check := func() (string, bool, error) {
		status, err := m.statusRecord(ctx, key, before, false, false, true)
		if err != nil {
			return "", false, err
		}
		after, err := m.journal.Read(key)
		if err != nil || !sameProbeTask(before, after) || ctx.Err() != nil {
			return "", false, errors.Join(reconcile.ErrPending, err, ctx.Err())
		}
		return status.NativeID, status.Running, nil
	}
	if !cached {
		return check()
	}
	return m.networkIdentity(ctx, key, before, check)
}

func (m *Manager) status(ctx context.Context, key string, probe bool) (ContainerStatus, error) {
	r, err := m.journal.Read(key)
	if err != nil {
		return ContainerStatus{}, err
	}
	if r.State.Pending != nil || !r.State.Applied.Present {
		return ContainerStatus{}, reconcile.ErrPending
	}
	return m.statusRecord(ctx, key, r, probe, true, true)
}

// startedRoutes gives a container that was just started again the routes of
// its spec, as a new start does: until they are there its identity is not
// proven and its queries are refused. A failure is left to the next pass.
func (d *DockerDriver) startedRoutes(ctx context.Context, key string, op reconcile.Operation) {
	err := func() error {
		s, id, err := d.parameters(key, op)
		if err != nil || len(s.allRoutes()) == 0 {
			return err
		}
		l, err := d.inspectNetworks(ctx, s, id)
		if err != nil {
			return err
		}
		got, err := d.Engine.ContainerInspect(ctx, id.Name)
		if err != nil {
			return err
		}
		inputs, err := d.inputLease(ctx, s, id, key, op.Target.Generation, "inspect")
		if err != nil {
			return err
		}
		if !d.matchContainer(ctx, got.Container, s, id, l, inputs.Files) {
			return engine.ErrOwnership
		}
		ready, err := containerRoutes(ctx, s, bridgeSpecs(l), got.Container, true)
		if err == nil && !ready {
			err = engine.ErrOwnership
		}
		return err
	}()
	if err != nil {
		logsub.Warnf(logsub.Engine, "task %s: routes not set after its start: %v", key, err)
	}
}

func (m *Manager) statusRecord(ctx context.Context, key string, r reconcile.Record, probe, inspectVolumes, inspectRoutes bool) (ContainerStatus, error) {
	started := time.Now()
	stage := "parameters"
	var networkTime, containerTime, inputTime, routeTime, volumeTime time.Duration
	if !probe && inspectRoutes {
		defer func() {
			if elapsed := time.Since(started); elapsed >= 200*time.Millisecond {
				logsub.Infof(logsub.Engine, "native identity stages: elapsed=%s network=%s container=%s inputs=%s routes=%s volumes=%s stage=%s", elapsed, networkTime, containerTime, inputTime, routeTime, volumeTime, stage)
			}
		}()
	}
	if !r.State.Applied.Present {
		return ContainerStatus{}, reconcile.ErrPending
	}
	op := reconcile.Operation{Kind: reconcile.Apply, Target: r.State.Applied}
	s, id, err := m.driver.parameters(key, op)
	if err != nil {
		return ContainerStatus{}, err
	}
	stage = "network"
	at := time.Now()
	l, err := m.driver.inspectNetworks(ctx, s, id)
	networkTime = time.Since(at)
	if err != nil {
		return ContainerStatus{}, err
	}
	stage = "container"
	at = time.Now()
	got, err := m.driver.Engine.ContainerInspect(ctx, id.Name)
	containerTime = time.Since(at)
	if err != nil {
		return ContainerStatus{}, err
	}
	stage = "inputs"
	at = time.Now()
	inputs, inputErr := m.driver.inputLease(ctx, s, id, key, op.Target.Generation, "inspect")
	inputTime = time.Since(at)
	if inputErr != nil {
		return ContainerStatus{}, inputErr
	}
	if !m.driver.matchContainer(ctx, got.Container, s, id, l, inputs.Files) {
		return ContainerStatus{}, engine.ErrOwnership
	}
	if got.Container.State.Running && inspectRoutes {
		stage = "routes"
		at = time.Now()
		ready, e := containerRoutes(ctx, s, bridgeSpecs(l), got.Container, false)
		routeTime = time.Since(at)
		if e != nil || !ready {
			return ContainerStatus{}, errors.Join(e, engine.ErrOwnership)
		}
	}
	if len(s.Volumes) > 0 && inspectVolumes {
		stage = "volumes"
		at = time.Now()
		refs, err := m.driver.originalVolumes(s, key, op)
		if err != nil {
			return ContainerStatus{}, err
		}
		err = m.driver.Volumes.InspectAll(ctx, refs, got.Container.ID)
		volumeTime = time.Since(at)
		if err != nil {
			return ContainerStatus{}, err
		}
	}
	status := ContainerStatus{NativeID: got.Container.ID, Running: got.Container.State.Running, Health: "disabled"}
	status.LogDriver = got.Container.HostConfig.LogConfig.Type
	stage = "complete"
	fact := containerops.TaskFact{Name: strings.TrimPrefix(got.Container.Name, "/"), Image: got.Container.Image, State: "unknown"}
	if run := s.RunImage(); containerops.ValidImageDigest(run) {
		// The applied record is the spec this container was made from.
		fact.ImageDigest = run
	}
	// matchContainer already proved the original network attachments. The
	// endpoints' own inspected IDs, independently of process Running, prove
	// whether every attachment currently has a native endpoint.
	endpointPresent := true
	for _, lease := range l {
		endpoint := taskEndpoint(got.Container.NetworkSettings, lease)
		endpointPresent = endpointPresent && endpoint != nil && endpoint.EndpointID != "" && endpoint.NetworkID == lease.NetworkID
	}
	fact.EndpointPresent = &endpointPresent
	if got.Container.RestartCount >= 0 {
		fact.RestartCount = uint64(got.Container.RestartCount)
	}
	state := got.Container.State
	if state.Restarting {
		fact.State = "restarting"
	} else if state.Running {
		fact.State = "running"
	} else if state.Status == container.StateExited || state.Dead {
		fact.State = "exited"
	}
	if state.Health != nil && len(state.Health.Log) > 0 {
		last := state.Health.Log[len(state.Health.Log)-1]
		if last.End.Unix() > 0 {
			result := "fail"
			if last.ExitCode == 0 {
				result = "pass"
			}
			fact.LastCheck = &containerops.TaskCheck{Checker: "docker-health", Status: result, At: uint64(last.End.Unix())}
		}
	}
	status.TaskFact = &fact
	status.StartedAt = got.Container.State.StartedAt
	status.Exit = engine.ObserveContainerExit(got.Container.State)
	// An exited run can be started again, also after a failed Start left
	// State.Error behind (only a successful Start clears it).
	status.Startable = engine.ContainerStartable(state) || !state.Running && !state.Paused && !state.Restarting && !state.Dead && state.Pid == 0 && state.Status == container.StateExited
	status.ProcessReady = containerProcessReady(state)
	status.Ready = status.ProcessReady
	if s.Process != nil && s.Process.Healthcheck != nil && len(s.Process.Healthcheck.Test) > 0 && s.Process.Healthcheck.Test[0] != "NONE" {
		status.HealthConfigured = true
		status.Health = "unknown"
		if got.Container.State.Health != nil {
			status.Health = string(got.Container.State.Health.Status)
		}
		status.Ready = status.Ready && status.Health == "healthy"
	}
	if s.Readiness != nil {
		status.HTTPConfigured = true
		status.HTTPReady = probe && containerProcessReady(state) && httpReady(ctx, s)
		status.Ready = status.Ready && status.HTTPReady
	}
	return status, nil
}
func (m *Manager) Close() error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	return m.journal.Close()
}

// initFlag is HostConfig.Init for a Task: set only when the Task asks for
// it, so a container made before the field existed still compares equal.
func initFlag(on bool) *bool {
	if !on {
		return nil
	}
	return &on
}

// hostInit is whether the container runs the engine's init (nil is off).
func hostInit(h *container.HostConfig) bool { return h.Init != nil && *h.Init }

func (d *DockerDriver) softMemory(limit, reservation int64) (membudget.Soft, bool) {
	if d.SoftMemory == nil {
		return membudget.Soft{}, false
	}
	return d.SoftMemory(uint64(max(limit, 0)), uint64(max(reservation, 0)))
}

// WorkloadsSlice is the cgroup parent of every container made under the
// workload-memory-budget feature. Its memory.high and memory.swap.high are
// the node's budget (the Runtime writes them).
const WorkloadsSlice = "sfc-workloads.slice"

// DaemonsSlice is the systemd slice of sfcd and sfed (packaging/systemd). No
// container is in it: containers are made under WorkloadsSlice, or, without
// the memory budget feature, under the engine's default system.slice, so the
// daemons' memory bound (node.yaml memory.daemons) never caps a workload.
const DaemonsSlice = "sfc-daemons.slice"

// SliceDir is the cgroup v2 directory of a systemd slice. systemd nests a
// slice under the slices its name spells out: a-b.slice is a.slice/a-b.slice.
func SliceDir(slice string) string {
	dir := "/sys/fs/cgroup"
	name := strings.TrimSuffix(slice, ".slice")
	for i := range name {
		if name[i] == '-' {
			dir += "/" + name[:i] + ".slice"
		}
	}
	return dir + "/" + slice
}

// Label keys the engine reads (sfed patch 0042); memory.swap.high only on a
// kernel that has it.
const (
	labelMemoryHigh     = "seafield.memory.high"
	labelMemorySwapHigh = "seafield.memory.swap.high"
)

// withSoftLabels adds the soft limits to a copy of labels. They are never part
// of the container's identity.
func withSoftLabels(labels map[string]string, s membudget.Soft) map[string]string {
	out := maps.Clone(labels)
	if out == nil {
		out = map[string]string{}
	}
	if s.High > 0 {
		out[labelMemoryHigh] = strconv.FormatUint(s.High, 10)
	}
	if s.SwapHigh > 0 {
		out[labelMemorySwapHigh] = strconv.FormatUint(s.SwapHigh, 10)
	}
	return out
}

// noteReservationIgnored logs, once per change, that the engine holds no
// reservation for a container whose spec has one (an engine on a kernel without
// the soft memory limit zeroes it with a warning): the container is not
// replaced for it, but it has no memory.low protection.
func noteReservationIgnored(name string, got, want int64) {
	key := "memory-reservation/" + name
	if got == 0 && want > 0 {
		logsub.Changed(logsub.Engine, key, "container %s: the engine holds no memory reservation (a kernel without the soft memory limit zeroes it), so it has no memory.low protection", name)
		return
	}
	logsub.ClearChanged(logsub.Engine, key)
}
