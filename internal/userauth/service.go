// SPDX-License-Identifier: Apache-2.0

// Package userauth is the SFCP user authentication adapter. It grants neither
// node membership nor legacy management rights to a user/session transport key.
package userauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/nodedirs"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/loginlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/servicecall"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/upstreamlog"
	"github.com/jay94ks/seafield/internal/vps"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func ticketBytes(t api.Ticket) []byte {
	t.Signature = nil
	b, _ := json.Marshal(t)
	return append([]byte("sfc-user-login-ticket-1\x00"), b...)
}

type Request struct {
	// Params is a typed method's request (methods.go). A typed method's
	// Request has nothing else but Schema, Method and Nonce.
	Params json.RawMessage `json:",omitempty"`
	Schema uint8
	Method string
	Nonce  [32]byte
}
type Envelope struct {
	Body      []byte
	Session   *access.Session `json:",omitempty"`
	Signature []byte          `json:",omitempty"`
	Relay     *Relay          `json:",omitempty"`
}

// envelopeWire carries Body as itself, not base64 (design O4).
type envelopeWire struct {
	Body      json.RawMessage
	Session   *access.Session `json:",omitempty"`
	Signature []byte          `json:",omitempty"`
	Relay     *Relay          `json:",omitempty"`
}

func (e Envelope) MarshalJSON() ([]byte, error) {
	body, err := sfcp.RawBody(e.Body)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelopeWire{body, e.Session, e.Signature, e.Relay})
}

func (e *Envelope) UnmarshalJSON(raw []byte) error {
	var w envelopeWire
	if err := sfcp.StrictJSON(raw, &w); err != nil {
		return err
	}
	*e = Envelope{Body: bytes.Clone(w.Body), Session: w.Session, Signature: w.Signature, Relay: w.Relay}
	return nil
}

type Reply struct {
	// Data is a typed method's reply (methods.go).
	Data      json.RawMessage `json:",omitempty"`
	Schema    uint8
	Code      string
	InputCode string `json:",omitempty"`
	// Resource, Needed and Free are the numbers of a capacity refusal
	// (NODE_CAPACITY, deployment.Shortage): which resource is short, what the
	// service needs and what the tenant has left on the node.
	Resource     string `json:",omitempty"`
	Needed, Free uint64 `json:",omitempty"`
	// Refusal says why a reply is not "ok" (devel/design/diagnostics.md
	// C2); older clients skip it.
	Refusal   *api.Refusal `json:",omitempty"`
	Node      string       `json:",omitempty"`
	RelayedBy string       `json:",omitempty"`
	// Leader is where a not-leader reply sends the client, and
	// SessionIssuer the session issuer a relayed login vouches for. Like
	// Node and RelayedBy they describe the route, not one method's answer.
	Leader        string       `json:",omitempty"`
	SessionIssuer *config.Peer `json:",omitempty"`
}

// lenient decodes a reply from sfcd: one JSON value, unknown fields
// ignored. Within a major sfcd may add reply fields in any release, and an
// older CLI or sfc-web skips the ones it does not know (Jay 2026-11-28
// 10:01 KST, devel/design/upgrades.md 3-3 rule 8a). Requests and signed or
// stored values stay strict.
func lenient(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return sfcp.ErrFrame
	}
	return nil
}

func strict(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return sfcp.ErrFrame
	}
	b, err := json.Marshal(target)
	if err != nil || !bytes.Equal(raw, b) {
		return sfcp.ErrFrame
	}
	return nil
}

type Service struct {
	// CertificateBodies gives the body this node holds of a certificate
	// record, for the certificate list; nil lists the records alone.
	CertificateBodies control.CertificateBodies
	// AdoptChecker asks the node whose current key is the given one for its
	// signed check of an old cluster's volume (SFCP adopt-check; the node asks
	// itself when it is this one).
	AdoptChecker func(context.Context, api.AdoptCheckQuery, [32]byte) (api.AdoptCheckReply, error)
	// ArchiveKeyReader asks the owner node of an archive for its package
	// header's boxes; a refusal is a fixed symbolic code. ArchiveKeyPutter gives
	// it the sealed data key.
	ArchiveKeyReader func(context.Context, control.VolumeArchiveKeyRow) (api.VolumeArchiveKeyRead, string, error)
	ArchiveKeyPutter func(context.Context, control.VolumeArchiveKeyRow, api.VolumeArchiveKeyPut) (api.VolumeArchiveKeyDone, string, error)
	// VPNKeyer starts, looks at or cancels a command of the server key (or shows it)
	// of the node whose current key is the given one (SFCP vpn-key; the node
	// keeps the request in memory).
	VPNKeyer func(context.Context, api.VPNKeyQuery, [32]byte) (api.VPNKeyReply, error)
	// CredentialAdopter stores one exported credential verifier as a builtin
	// record (voters only): it opens its own box of the export and seals the
	// verifier under a data key held in the voters' node boxes.
	CredentialAdopter func(ctx context.Context, view cluster.View, q api.AdoptCredentialQuery) (api.AdoptCredentialReply, string)
	// CertificateAdopter opens one exported certificate from its own box,
	// checks its chain and key, gives it a new id and prepares its first body
	// (leader only); it answers the record the importer commits with
	// create-cert-record. The session is the caller's: its user is the
	// record's creator. An error answer is the method code.
	CertificateAdopter func(ctx context.Context, view cluster.View, session access.Session, q api.AdoptCertificateQuery) (api.AdoptCertificateReply, string)
	// Changes, when set, serves change watches (purpose ChangeWatch).
	Changes *ChangeFeed
	// Events, when set, carries the event topics a change watch may add.
	Events                   *eventbus.Bus
	CertificateWriter        func(context.Context, access.Session, CertificateInput) (certstore.Certificate, error)
	ProviderCredentialSealer func(context.Context, access.Session, ProviderCredentialInput) (vps.SealedCredential, error)
	// ProviderKeyLender opens a DNS or ACME key for the web (voters only,
	// borrow-provider-key; devel/design/provider-accounts.md §4).
	ProviderKeyLender func(context.Context, access.Session, ProviderKeyRequest) (ProviderKey, error)
	// VPSOfferReader reads an account's live catalogue (voters only).
	VPSOfferReader func(context.Context, access.Session, control.VPSOfferQuery) (control.VPSOffer, error)
	// NodeShellLiveReader reads the leader's live open-session activity
	// (buildinfo.MemberNodeShellActivityMemoryV1); nil or an error shows the
	// committed rows only.
	NodeShellLiveReader func(context.Context) (map[string]control.NodeShellLive, error)
	// VPSStatusReader reads the leader's live VPS cost watch.
	VPSStatusReader func(context.Context) (control.VPSStatus, error)
	// VPSLogsReader asks the leader to read a VPS server's sfcd log over
	// SSH for user (devel/design/vps-nodes.md §7a).
	VPSLogsReader func(ctx context.Context, user string, q control.VPSLogsQuery) (control.VPSLogs, error)
	// VPSLoginReader asks the leader for an installing managed server's
	// vendor SSH login; VPSJoinRetrier asks it to run the server's SSH
	// step now.
	VPSLoginReader func(ctx context.Context, user string, q control.VPSServerQuery) (control.VPSLogin, error)
	VPSJoinRetrier func(ctx context.Context, user string, q control.VPSServerQuery) (control.VPSRetryJoin, error)
	// OwnedVPSStatusReader reads the leader's owned VPS readings.
	OwnedVPSStatusReader func(context.Context) (control.OwnedVPSStatus, error)
	// OwnedVPSInstancesReader asks the leader for an Owned-vendor account's
	// VMs (attach picker).
	OwnedVPSInstancesReader func(context.Context, string) ([]control.OwnedVPSInstance, error)
	// ClusterBackupCertificates returns the sealed certificate bodies this
	// voter holds for the records of the backed-up state (the section a
	// backup carries after the snapshot) and how many records it holds no
	// body for. The keys stay sealed.
	ClusterBackupCertificates func(state.State) (section []byte, missing int, err error)
	// ClusterBackupSecrets returns the secret-items section of a backup: each
	// item opened by a holder and sealed straight to recipient, the one-time key
	// the committed backup record names, and what no holder could give, by kind.
	ClusterBackupSecrets func(ctx context.Context, s state.State, recipient [32]byte, operation string) (section []byte, missing []clusterbackup.SecretsMissing, err error)
	IngressObserver      func(context.Context, control.IngressRead) (control.IngressPage, error)
	ServiceCaller        func(context.Context, control.ServiceCallRead) (servicecall.Result, error)
	// IngressLister answers ingress-list; its selection is checked again here.
	IngressLister func(context.Context, control.IngressListRead) (control.IngressList, error)
	// LifecycleTrial runs a trial of a lifecycle script on this node.
	LifecycleTrial     func(context.Context, control.LifecycleTrialRead, []byte) (checker.TrialResult, error)
	ServiceCallLimiter *servicecall.Limiter
	CDProber           func(context.Context, control.CDProbeRead) (deployment.GitProbeResult, error)
	VolumeFiles        VolumeFileRunner
	DNSObserver        func(context.Context, control.NetworkDNSTarget) (control.DNSPolicyView, error)
	NetworkObserver    func(context.Context, control.NetworkReadTarget) (control.NetworkClosureStatus, error)
	NodeDrainPlanner   func(context.Context, cluster.View, access.Session, int64, control.NodeDrainQuery) (control.NodeDrainPlan, error)
	NodeDiagnostics    func(context.Context, control.NodeDiagnosticsRead) (control.NodeDiagnosticsBundle, error)
	NodeLogs           func(context.Context, control.NodeLogsRead) (control.NodeLogsPage, error)
	// ClusterImages answers a cluster-images read on the store's server:
	// a ClusterImagesPage for a Query, ClusterImagesDiscarded for a Discard.
	ClusterImages func(context.Context, control.ClusterImagesRead) (any, error)
	NodeSfcdLogs  func(context.Context, control.NodeSfcdLogsRead) (control.NodeSfcdLogsPage, error)
	NodeInspect   func(context.Context, control.NodeInspectRead) (control.NodeInspectReply, error)
	// NodeKeyStatus asks node (its current owner key) what node key it holds.
	NodeKeyStatus func(context.Context, string, [32]byte) (control.NodeKeyStatus, error)
	// NodeDirs asks node (its current owner key) for one page of the
	// sub-directory names of a directory of it.
	NodeDirs            func(context.Context, string, [32]byte, nodedirs.Request) (nodedirs.Reply, error)
	NodeDiskChanger     func(context.Context, control.NodeDiskRead) (control.NodeDiskResult, error)
	LogsClearer         func(context.Context, access.Session, control.LogsClear) ([]control.LogsClearNode, error)
	StoredLogsReader    func(context.Context, access.Session, control.StoredLogsQuery) ([]control.StoredLogsNode, error)
	NodeFirewall        func(context.Context, control.NodeFirewallRead) (control.NodeFirewallResult, error)
	IngressSlotHold     func(context.Context, access.Session, control.IngressSlotHold) (control.IngressSlotHoldResult, error)
	IngressSlotHoldPeer func(ctx context.Context, node string) (peer sfcp.Peer, local bool, err error)
	IngressHealth       func(context.Context, access.Session, control.IngressHealth) (control.IngressHealthResult, error)
	// IngressHealthLister answers ingress-health-list.
	IngressHealthLister func(context.Context, access.Session, control.IngressHealthListQuery) (control.IngressHealthList, error)
	NodeForceProbe      func(context.Context, cluster.View, control.NodeForcePlan) (lifecycle.RemovalProbe, error)
	// HolderEvidence collects the remaining voters' holder receipts for taking
	// the named voter away; nil when it needs none.
	HolderEvidence    func(context.Context, cluster.View, string) (*control.HolderEvidence, error)
	ImageBuildDraft   func(context.Context, control.ImageBuildDraftCall) (imagebuild.DraftResponse, error)
	ImageBuildGit     func(context.Context, control.ImageBuildGitCall) (imagebuild.GitSaveResponse, error)
	ImageBuildSource  func(context.Context, control.ImageBuildSourceRead) (control.ImageBuildSourceResult, error)
	ImageBuildContent func(context.Context, control.ImageBuildContentRead) (control.ImageBuildContentPage, error)
	ImageBuildCache   func(context.Context, control.ImageBuildCacheRead) (control.ImageBuildCachePage, error)
	ImageBuildCaches  func(context.Context, access.Session, string, control.ImageBuildQuery, string) (control.ImageBuildPage, error)
	ImageBuildLogs    func(context.Context, control.ImageBuildLogRead) (control.ImageBuildLogPage, error)
	ImageContent      func(context.Context, control.ImageContentRead) (ImageContentSource, error)
	// FolderBuilds takes the folders of `sfcli build <folder>`; every server
	// relays them to the builder node.
	FolderBuilds FolderTargetOpener
	// folderJudge replaces the policy judgement in transport tests.
	folderJudge func(context.Context, access.Session, FolderBuildBegin) (control.FolderBuildPlace, string)
	// RegistryPush builds the pusher of one image push; set on servers that run workloads.
	RegistryPush          RegistryPushOpener
	ImageBuildBaseContent func(context.Context, control.ImageBuildBaseContentRead) (ImageContentSource, error)
	RegistryCatalog       func(context.Context, control.RegistryCatalogueRead) (control.RegistryCatalogueResult, error)
	RegistryPrune         func(context.Context, control.RegistryPruneRead, bool) (control.RegistryPruneView, error)

	EventReader func(context.Context, cluster.View, access.Session, eventlog.Query) (eventlog.Page, error)
	// LoginRecorder keeps one judged login on this node (loginlog); it runs
	// on the login path. LoginRecords reads a user's records cluster-wide.
	LoginRecorder func(loginlog.Record)
	LoginRecords  func(context.Context, cluster.View, access.Session, loginlog.Query) (loginlog.Page, error)
	// DNSUpstreamStatus and DNSUpstreamFailures read the nodes' upstream
	// DNS logs (upstreamlog) after the session was admitted.
	DNSUpstreamStatus   func(context.Context, cluster.View, api.DNSUpstreamStatusQuery) (api.DNSUpstreamStatusReply, error)
	DNSUpstreamFailures func(context.Context, cluster.View, upstreamlog.Query) (upstreamlog.Page, error)
	NodeObservations    NodeObservations
	// StoredObservations are the reports this server already has. It asks no
	// server and does not wait; it keeps the next ones coming.
	StoredObservations StoredObservations
	// ListenerWaits lists an unfinished deploy's listeners that are applied
	// and not healthy, with the last failed backend check.
	ListenerWaits func(context.Context, cluster.View, string, string) []string
	// WantObservations keeps every server's node observations arriving
	// while a watch on report events is open (node-observation-topics.md
	// 2: web and AI readers). Nil when the node has no Topic channel.
	WantObservations func() (release func())
	// WantLogins keeps the login notices of user arriving from every server
	// while that user's watch of eventbus.TopicLogin is open. Nil when the
	// node has no Topic channel.
	WantLogins             func(user string) (release func())
	NodeShellLifetime      context.Context
	NodeShellOpen          func(context.Context, string) (NodeShellStream, error)
	ContainerLifetime      context.Context
	ContainerPlanner       func(context.Context, control.ContainerSessionPlan) (containerops.Target, error)
	ContainerRunner        func(context.Context, access.Session, containerops.SessionIntent, *ContainerChannel) error
	ContainerExecObserver  func(context.Context, access.Session, containerops.SessionIntent) (containerops.ExecStatus, error)
	ImageCachePlanner      func(context.Context, control.ImageCacheRead) (images.CachePlan, error)
	ContainerObserver      func(context.Context, control.ContainerRead) (containerops.Result, error)
	ImageResolver          func(context.Context, control.ImageResolveRead) (control.ImageResolveResult, error)
	ExternalRegistryProber func(context.Context, control.ExternalRegistryProbeRead) (json.RawMessage, error)
	Engine                 *cluster.Engine
	Mesh                   *sfcp.Transport
	Self                   *identity.Identity
	Policy                 control.Policy
	// Optional committed policy gate for an existing static root. No credential
	// provider or streaming adapter may run before its activation boundary.
	Enabled     func(state.State) bool
	Credentials *credentials.Backend
	// Receipts is this node's live receipt store; nil writes none.
	Receipts *live.Receipts
	// RecoveryReporter commits a recovery card report signed by this voter
	// (recovery-report) and returns its result code.
	RecoveryReporter      func(context.Context, control.RecoveryReport) (state.Code, error)
	LifecycleSourceReader func(context.Context, control.LifecycleSourceRead) (checker.SourcePage, error)
	CheckerSources        SourceArtifacts
	VaultWriter           func(context.Context, access.Session, SecretRequest) (secrets.WriteObservation, error)
	VaultApprover         func(context.Context, access.Session, SecretRequest, string) (secrets.Approval, error)
	VolumeObserver        func(context.Context, volumes.NativeReady) (volumes.Usage, error)
	VolumeSourceObserver  func(context.Context, volumes.NativeReady) (control.VolumeBackupSource, error)
	VolumeMoveObserver    func(context.Context, volumes.NativeReady) (control.VolumeMoveRecipe, error)
	NodeStorageObserver   func(context.Context, nodestorage.Root) (nodestorage.Space, error)
}

func (s Service) Serve() error {
	if s.Engine == nil || s.Mesh == nil || s.Self == nil || s.Self.Public != [32]byte(s.Mesh.LocalKey()) || s.Policy.Cluster == ([32]byte{}) {
		return sfcp.ErrAdmission
	}
	if err := s.Mesh.OnManagement(sfcp.User, s.handle); err != nil {
		return err
	}
	if err := s.Mesh.OnManagement(sfcp.NodeShell, s.handleNodeShell); err != nil {
		return err
	}
	if err := s.Mesh.OnManagement(sfcp.ClusterBackup, s.handleClusterBackup); err != nil {
		return err
	}
	if s.VolumeFiles != nil {
		if err := s.Mesh.OnManagement(sfcp.VolumeFile, s.handleVolumeFile); err != nil {
			return err
		}
	}
	if s.ImageContent != nil || s.ImageBuildBaseContent != nil {
		if err := s.Mesh.OnManagement(sfcp.ImageContent, s.handleImageContent); err != nil {
			return err
		}
	}
	if err := s.Mesh.OnManagement(sfcp.FolderBuild, s.handleFolderBuild); err != nil {
		return err
	}
	if s.RegistryPush != nil {
		if err := s.Mesh.OnManagement(sfcp.RegistryPush, s.handleRegistryPush); err != nil {
			return err
		}
	}
	if s.ContainerPlanner != nil || s.ContainerRunner != nil || s.ContainerExecObserver != nil {
		if err := s.Mesh.OnManagement(sfcp.ContainerSession, s.handleContainerSession); err != nil {
			return err
		}
	}
	if s.Changes != nil {
		if err := s.Mesh.OnManagement(sfcp.ChangeWatch, s.handleChangeWatch); err != nil {
			return err
		}
	}
	if s.VaultWriter != nil || s.VaultApprover != nil || s.CertificateWriter != nil {
		return s.Mesh.OnManagement(sfcp.SecretInput, s.secretInput)
	}
	return nil
}

func (s Service) handle(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame) error {
	if frame.Kind != 1 && frame.Kind != 3 {
		return sfcp.ErrFrame
	}
	digest := sha256.Sum256(frame.Fields[0].Value)
	if !bytes.Equal(digest[:], frame.Fields[1].Value) {
		return sfcp.ErrFrame
	}
	var envelope Envelope
	var request Request
	if strict(frame.Fields[0].Value, &envelope) != nil || strict(envelope.Body, &request) != nil || request.Schema != 1 || request.Nonce == ([32]byte{}) {
		return sfcp.ErrFrame
	}
	credentialRequest := request.credentialRequest()
	if credentialRequest || request.Method == api.InitialCredentialStageMethod.Name {
		defer clear(request.Params)
		defer clear(envelope.Body)
		defer clear(frame.Fields[0].Value)
	}
	// Finite RPCs send their write EOF before receiving the result. Consume
	// it before even an early denial: otherwise the QUIC handler can return
	// and STOP_SENDING before the client sends FIN, losing a valid reply at
	// send-eof. It also prevents trailing bytes from accompanying an effect.
	// These input streams negotiate continue before their body/EOF.
	if request.Method != api.LifecycleSourceStageMethod.Name && request.Method != api.ServiceCallMethod.Name && request.Method != api.AppPlanStreamMethod.Name && request.Method != api.CheckerSourceStageMethod.Name {
		if err := streamEOF(stream); err != nil {
			return err
		}
	}
	// This finite, sessionless query identifies this responding daemon, including
	// before enrollment or while quorum is unavailable. No relay or login grant
	// is accepted, and no cluster catalog is read for this public metadata.
	if request.Method == api.ServerVersionMethod.Name {
		if _, ok := paramsOf(request, api.ServerVersionMethod); !ok || frame.Kind != 1 || envelope.Session != nil || envelope.Relay != nil || len(envelope.Signature) != 0 {
			return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "server-version is a sessionless unary query: params ok=%v kind=%d (want 1) session=%v relay=%v signature=%d bytes (want 0)", ok, frame.Kind, envelope.Session != nil, envelope.Relay != nil, len(envelope.Signature))
		}
		if _, err := s.binding(conn, frame.Kind, envelope); err != nil {
			return err
		}
		v := localServerVersion()
		v.Features, v.ClusterFeatures = buildinfo.Own.Names(), s.Engine.ClusterFeatures().Names()
		return s.respond(stream, frame, digest, sessionlessReply(v))
	}
	// An unknown method, or params that do not decode as its typed request
	// (schema, unknown fields, lengths, enum values), is a format error. It
	// is answered before any state read or signature check, so "invalid"
	// says nothing about the caller, its session or the cluster.
	if _, typed, ok := request.typedMethod(); !typed || !ok {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "invalid"}, "method is not a typed method of this server (typed=%v) or its params do not decode as the typed request (decoded=%v)", typed, ok)
	}
	if s.Enabled != nil {
		local, err := s.Engine.Read(ctx, false)
		if err != nil || !s.Enabled(local.State) {
			return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "the local state is not readable (failed=%v) or user access is not enabled on it", err != nil)
		}
	}
	if !request.validCredentialFields(envelope, frame.Kind) {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "the envelope does not fit the method's credential shape (kind %d, session=%v, relay=%v)", frame.Kind, envelope.Session != nil, envelope.Relay != nil)
	}
	keyLogin := request.Method == api.ChallengeMethod.Name || request.Method == api.LoginMethod.Name
	binding, err := s.relayBinding(conn, frame.Kind, envelope, keyLogin)
	if err != nil {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "the connection binding is refused (the connection is not the one the request was bound to)")
	}
	if frame.Kind == 3 && request.Method == api.EnrollAdminMethod.Name {
		return sfcp.ErrAdmission
	}
	// A card's recovery session reaches only its own credentials: no read
	// path that checks only VerifySession lets it see more.
	if envelope.Session != nil && access.IsRecoverySession(*envelope.Session) && !recoverySessionMethod(request.Method) {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "the session is a recovery session and this method is not one a recovery session may call")
	}

	local, err := s.Engine.Read(ctx, false)
	if err != nil {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "unavailable"}, "the local state could not be read")
	}
	catalog, err := s.Policy.Catalog(local.State)
	if err == nil && (keyLogin || credentialRequest) && !s.nodeLoginAllowed(local.State, catalog, "") {
		// A member that cannot issue sessions (a non-voter, such as a public
		// gateway that only takes connections) relays a private-key login to
		// the leader, which issues the session; the user's proof is bound to
		// the caller's key and this connection, so the relay learns nothing
		// it could reuse. A password or token is never relayed.
		if keyLogin && frame.Kind == 1 {
			return s.respond(stream, frame, digest, s.forwardLogin(ctx, local.State, envelope, binding))
		}
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "not-session-issuer"}, "this node cannot issue sessions and the request is not a relayable private-key login (keyLogin=%v, kind=%d)", keyLogin, frame.Kind)
	}
	if err != nil || !s.nodeRequestAllowed(local.State, catalog, request, envelope) {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "this node does not take this request: the catalog is unreadable (failed=%v) or the node policy (CLI and relay rules) refuses the method", err != nil)
	}

	if envelope.Relay != nil && envelope.Relay.ServiceCall != nil && request.Method != api.ServiceCallMethod.Name {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "invalid"}, "a service-call relay carries only the service-call method")
	}
	if envelope.Relay != nil && envelope.Relay.LifecycleTrial != nil && request.Method != api.LifecycleTrialMethod.Name {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "invalid"}, "a lifecycle-trial relay carries only the lifecycle-trial method")
	}
	// A Git probe consumes credentials installed on this exact provider. It
	// must never become a leader relay with another node's local profiles.
	if request.Method == api.CDProbeMethod.Name && envelope.Relay != nil {
		return s.refuse(stream, frame, digest, request.Method, Reply{Schema: 1, Code: "denied"}, "a Git probe uses credentials installed on this provider and is never relayed")
	}
	if request.Method == api.ServiceCallMethod.Name {
		return s.streamServiceCall(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.Method == api.LifecycleTrialMethod.Name {
		return s.streamLifecycleTrial(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.lifecycleEditorRequest() {
		return s.streamLifecycleSource(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.Method == api.AppPlanStreamMethod.Name {
		return s.streamAppPlan(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.initialCredentialRequest() {
		return s.handleInitialCredential(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.compatPasswordRequest() {
		return s.handleCompatPassword(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	if request.Method == api.RecoveryCardNewMethod.Name {
		return s.recoveryCardNew(ctx, stream, frame, digest, envelope, request, binding)
	}
	if request.checkerArtifactRequest() {
		return s.streamCheckerSource(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	reply := Reply{Schema: 1, Code: "denied"}
	if !request.localMethod() && request.Method != api.CDProbeMethod.Name && !s.Engine.IsLeader() && frame.Kind == 1 && envelope.Session != nil {
		reply = s.forward(ctx, envelope, binding)
		return s.respond(stream, frame, digest, reply)
	}
	if request.Method == api.IngressSlotHoldMethod.Name && frame.Kind == 1 && envelope.Session != nil {
		if relayed, ok := s.relayIngressSlotHold(ctx, request, envelope, binding); ok {
			return s.respond(stream, frame, digest, relayed)
		}
	}
	if request.Method == api.IngressHealthMethod.Name && frame.Kind == 1 && envelope.Session != nil {
		if relayed, ok := s.relayIngressHealth(ctx, request, envelope, binding); ok {
			return s.respond(stream, frame, digest, relayed)
		}
	}
	var view cluster.View
	if request.localMethod() {
		view, err = s.Engine.Read(ctx, false)
	} else if request.Method == api.ChallengeMethod.Name || request.Method == api.LoginMethod.Name || credentialRequest || request.Method == api.CDProbeMethod.Name {
		view, err = s.authenticationView(ctx)
	} else {
		view, err = s.Engine.Read(ctx, true)
	}
	if err == nil && s.Enabled != nil && !s.Enabled(view.State) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	if err == nil {
		s.Policy, err = s.Policy.Current(view.State)
	}
	if err != nil {
		reply.Code = cluster.ReplyUnavailable
		if !s.Engine.IsLeader() && request.Method != api.CDProbeMethod.Name {
			reply.Code = cluster.ReplyNotLeader
			_, id := s.Engine.Leader()
			reply.Leader = string(id)
		}
	} else if catalog, err := s.Policy.Catalog(view.State); err == nil {
		if !s.nodeRequestAllowed(view.State, catalog, request, envelope) {
			return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
		}
		if request.Method == api.EnrollAdminMethod.Name {
			reply = s.enroll(ctx, view, catalog, binding, request, envelope)
		} else if method, op, ok := operationMethod(request); ok {
			reply = s.operationReply(ctx, view, catalog, binding, method, op, envelope)
		} else if credentialRequest {
			source, sourceErr := conn.CredentialSource()
			if sourceErr == nil {
				reply = s.credential(ctx, catalog, binding, request, envelope, source)
			}
		} else if keyLogin {
			reply = s.keyLogin(catalog, binding, request, envelope)
			if q, ok := paramsOf(request, api.LoginMethod); ok {
				source, _ := conn.CredentialSource()
				s.recordLogin(&q.Ticket, q.LoginClient, source, reply, "denied")
			}
		} else if request.Method == api.SessionRenewMethod.Name {
			reply = s.renewSession(view, catalog, binding, request, envelope)
		} else if request.Method == api.CDProbeMethod.Name {
			if reply = s.execute(catalog, binding, request, envelope); reply.Code == "ok" {
				reply = s.cdProbeReply(ctx, view, *envelope.Session, request)
			}
		} else {
			call := ctx
			if request.Method == api.IngressListMethod.Name || request.Method == api.IngressHealthListMethod.Name {
				// The owner calls end when this caller stops waiting.
				var cancel context.CancelFunc
				call, cancel = sfcp.UntilCallerGone(ctx, stream)
				defer cancel()
			}
			reply = s.typedQuery(call, view, catalog, binding, request, envelope)
		}
	}
	return s.respond(stream, frame, digest, reply)
}

func (s Service) respond(stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, reply Reply) error {
	// A refusal without a recorded reason (record) still names the code and
	// the place that sent it, at diagnostics debug.
	if reply.Code != "ok" && reply.Code != "" && reply.Refusal == nil && logsub.DebugOn(logsub.Diag) {
		logsub.Debugf(logsub.Diag, "user request answered %q without a recorded reason, sent from %s", reply.Code, callSite(2))
	}
	return s.send(stream, frame, digest, reply)
}

// refuse logs the specific reason a request is refused (the check, with the
// expected and the actual where they are known; never a secret or an input)
// and answers with reply. Detail is at diagnostics debug only; the reply and
// its committed text are unchanged.
func (s Service) refuse(stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, method string, reply Reply, format string, args ...any) error {
	logsub.Debugf(logsub.Diag, "refused %s: %s: "+format, append([]any{method, reply.Code}, args...)...)
	return s.send(stream, frame, digest, reply)
}

// callSite names the function and line skip frames above its caller.
func callSite(skip int) string {
	pc, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "unknown"
	}
	name := "?"
	if f := runtime.FuncForPC(pc); f != nil {
		name = f.Name()
	}
	return fmt.Sprintf("%s (%s:%d)", name, filepath.Base(file), line)
}

func (s Service) send(stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, reply Reply) error {
	if reply.Node == "" {
		reply.Node = s.Self.Actor()
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	defer clear(raw)
	return sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.User, Kind: 2, Request: frame.Request, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}})
}

// operationReply answers an operation method: its code, and its
// OperationReply in Data.
func (s Service) operationReply(ctx context.Context, view cluster.View, c access.Catalog, binding userBinding, method string, op control.UserOperation, envelope Envelope) Reply {
	ctx, why := withRefusals(ctx)
	out, code := s.operation(ctx, view, c, binding, method, op, envelope)
	if code != "ok" {
		actor := ""
		if why.verified {
			actor = envelope.Session.User
		}
		record(method, actor, code, why.r)
	}
	addStandaloneExtensionOutcome(&out, op)
	if code == "ok" && out.Result != nil && out.Result.Code == state.Invalid && control.CommandKey(op.Change.Action) == control.AppsKey {
		out.Refusal = s.explainAppsInvalid(view, op)
	}
	if code == "ok" && out.Result != nil && op.Reason != nil {
		reason := *op.Reason
		out.OperationReason = &reason
	}
	reply := Reply{Schema: 1, Code: code}
	if code != "ok" {
		reply.Refusal = why.r
	}
	if out.Code, out.Node, out.RelayedBy = "", "", ""; out != (api.OperationReply{}) {
		data, err := json.Marshal(out)
		if err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		reply.Data = data
	}
	return reply
}

func (s Service) operation(ctx context.Context, view cluster.View, c access.Catalog, binding userBinding, method string, op control.UserOperation, envelope Envelope) (api.OperationReply, string) {
	denied := func() (api.OperationReply, string) { return api.OperationReply{}, "denied" }
	found := func(result state.Result) (api.OperationReply, string) {
		return api.OperationReply{Found: true, Result: &result}, "ok"
	}
	if envelope.Session == nil {
		return denied()
	}
	// The entry as sfcd writes it, features included, so result and resume
	// find the receipt of an operation that used one.
	command, err := control.EntryCommand(op)
	current := *envelope.Session
	if err != nil || current.User != op.Session.User || current.Key != binding.key {
		return denied()
	}
	if access.VerifyRequest(current, binding.challenge, envelope.Body, envelope.Signature) != nil {
		refuseBecause(ctx, api.Refusal{Code: api.RefuseRequestSignature, Reason: "the request is not signed by this login's key"})
		return denied()
	}
	requestVerified(ctx)
	sessionDenied := func(session access.Session, now int64) (api.OperationReply, string) {
		if r := sessionRefusal(c, session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), now); r != nil {
			refuseBecause(ctx, *r)
		}
		return denied()
	}
	if method == api.ResultMethod.Name {
		if sameSession(current, op.Session) && op.SelfLogout() {
			_, err = s.Policy.Operation(c, command, true)
		} else {
			if now := time.Now().Unix(); c.VerifySession(current, s.Policy.Cluster, s.Policy.Issuer(current.Issuer), now) != nil {
				return sessionDenied(current, now)
			}
		}
		if err != nil || op.VerifyOriginal(s.Policy.Cluster) != nil {
			return denied()
		}
		if result, ok := s.Policy.LookupOperationResult(view.State, op, command); ok {
			return found(result)
		}
		if view.State.ModuleExpired(command) {
			return api.OperationReply{}, "expired"
		}
		return api.OperationReply{}, "ok"
	}
	if method == api.ResumeMethod.Name {
		now := time.Now().Unix()
		if op.At > now+c.ClockSkew() {
			refuseBecause(ctx, signedAheadRefusal(op.At, now, c.ClockSkew()))
			return denied()
		}
		if op.VerifyOriginal(s.Policy.Cluster) != nil || s.Policy.AuthorizeResume(view.State, c, op, current, now) != nil {
			return denied()
		}
		if result, ok := s.Policy.LookupOperationResult(view.State, op, command); ok {
			return found(result)
		}
		if view.State.ModuleExpired(command) {
			return api.OperationReply{}, "expired"
		}
		// Missing is uncertain; the caller explicitly authorized replay of the
		// SAME immutable command, never a new actor/ID/CAS or automatic retry.
		if _, err = s.Policy.Operation(c, command, false); err != nil {
			return denied()
		}
	} else {
		if !sameSession(current, op.Session) {
			return denied()
		}
		if _, err = s.Policy.Operation(c, command, false); err != nil {
			return denied()
		}
		now := time.Now().Unix()
		// op.At is the signing computer's clock (at least its session's
		// IssuedAt); allow the same skew as a session's issue time.
		if !access.RecentWithin(op.At, now, 300, c.ClockSkew()) {
			if op.At > now {
				refuseBecause(ctx, signedAheadRefusal(op.At, now, c.ClockSkew()))
			} else {
				refuseBecause(ctx, api.Refusal{Code: api.RefuseOperationStale, Reason: "this change was signed more than 5 minutes ago by this server's clock; prepare it again", Skew: (op.At - now) * 1000})
			}
			return denied()
		}
		if c.VerifySession(op.Session, s.Policy.Cluster, s.Policy.Issuer(op.Session.Issuer), now) != nil {
			return sessionDenied(op.Session, now)
		}
	}
	if view.State.ModuleExpired(command) {
		if result, ok := s.Policy.LookupOperationResult(view.State, op, command); ok {
			return found(result)
		}
		return api.OperationReply{}, "expired"
	}
	if result, ok := s.Policy.LookupOperationResult(view.State, op, command); ok {
		return found(result)
	}
	if s.Policy.CheckAppSubmission(view.State, op) != nil {
		return denied()
	}
	if err := s.Policy.CheckStandaloneExtensionSubmission(view.State, op, time.Now().Unix()); err != nil {
		if errors.Is(err, control.ErrStandaloneExtensionExpired) {
			return api.OperationReply{StandaloneExtensionCode: "STANDALONE_TTL_EXPIRED"}, "conflict"
		}
		return denied()
	}
	if op.Change.Action == "force-remove-node" {
		force, decodeErr := schema.Decode[control.NodeForceChange](op.Change.Payload)
		if decodeErr != nil {
			return denied()
		}
		now := time.Now().Unix()
		if !force.Probe.Valid() || !access.Fresh(force.Probe.FinishedAt, now, 30) {
			return api.OperationReply{}, "conflict"
		}
	}
	// X10: the command already carries the features the operation's change
	// uses (control.EntryCommand); CommandFeatures adds the ones that depend
	// on the state and members now. The leader refuses it while a member
	// lacks them.
	if command.Features, err = s.Policy.CommandFeatures(op, view.State, s.Engine.ClusterFeatures()); err != nil {
		// The change itself names what cannot be used (a Routable kind
		// this build has no feature for, or a payload its features cannot
		// be read from): a request error, refused before anything is written.
		// The session's authorization for this operation (Policy.Operation
		// above) is already decided, so an unauthorized session never
		// learns which feature is missing from this answer.
		if errors.Is(err, control.ErrRoutableFeature) {
			refuseBecause(ctx, api.Refusal{Code: api.RefuseFeatureUnavailable, Reason: shortReason(err.Error())})
		}
		return api.OperationReply{}, "invalid"
	}
	committed, err := s.Engine.Submit(ctx, command)
	if err != nil {
		if errors.Is(err, cluster.ErrUnknown) {
			return api.OperationReply{}, "unknown"
		}
		if errors.Is(err, cluster.ErrFeatureUnavailable) {
			// Refused before anything was written, so the outcome is
			// known (X8 step 9: it read as "not known yet").
			refuseBecause(ctx, api.Refusal{Code: api.RefuseFeatureUnavailable, Reason: "this change needs " + command.Features.String() + " on every cluster member; upgrade the members that lack it (sfcli cluster upgrade status)", Wait: &api.RefusalWait{On: "feature"}})
			return api.OperationReply{}, "invalid"
		}
		// Nothing was written; say why in the log (X8 step 9 showed only
		// "unavailable").
		logsub.Warnf(logsub.Raft, "user operation %s (%s) not submitted: %v", command.RequestID, op.Change.Action, err)
		return api.OperationReply{}, "unavailable"
	}
	// A refused change says why in the log (the refusal-reason rule): the
	// committed text is fixed, the explanation has the values. Repeats of
	// one reason log once; an applied change forgets it.
	var explain func(state.State, state.Command) string
	key := ""
	switch op.Change.Action {
	case control.GrantPortPermitAction, control.RevokePortPermitAction:
		explain, key = s.Policy.ExplainPortPermit, "port-permit/refused"
	case control.GrantTransitPermitAction, control.RevokeTransitPermitAction:
		explain, key = s.Policy.ExplainTransitPermit, "transit-permit/refused"
	case control.ReserveVPNAddressAction, control.ReleaseVPNAddressAction, control.AdoptVPNAddressAction:
		explain, key = s.Policy.ExplainVPNAddress, "vpn-address/refused"
	case control.PutVirtualAppAction, control.DeleteVirtualAppAction, control.AdoptVirtualAppAction:
		explain, key = s.Policy.ExplainVirtualApp, "virtual-app/refused"
	case control.IngressTreeChangeAction:
		explain, key = s.Policy.ExplainIngressTree, "ingress-tree/refused"
	}
	if explain != nil {
		if committed.Result.Code == state.Applied {
			logsub.ClearChanged(logsub.Raft, key)
		} else if after, readErr := s.Engine.Read(ctx, false); readErr == nil {
			logsub.Changed(logsub.Raft, key, "%s refused (code %d): %s", op.Change.Action, committed.Result.Code, explain(after.State, command))
		}
	}
	if committed.Result.Code == state.Expired {
		return api.OperationReply{}, "expired"
	}
	if committed.Result.Code == state.LedgerFull {
		return api.OperationReply{}, "ledger-full"
	}
	// The same signed operation may already be in the ledger with other
	// features (an earlier submit that named the catalog switch, committed
	// while this one was on its way): the FSM refuses this entry as a
	// request conflict, and the answer is that original's result.
	if committed.Result.Code == state.RequestConflict {
		if after, err := s.Engine.Read(ctx, false); err == nil {
			if result, ok := s.Policy.LookupOperationResult(after.State, op, command); ok {
				return found(result)
			}
		}
	}
	s.fileReceipt(ctx, view.State, op, committed.Result)
	out, code := found(committed.Result)
	out.RootRevision = committed.Result.Revision
	return out, code
}

// fileReceipt writes the live receipt of an applied app operation to this
// node's store. The change is committed either way, so a failure is only
// logged.
func (s Service) fileReceipt(ctx context.Context, before state.State, op control.UserOperation, result state.Result) {
	if s.Receipts == nil || result.Code != state.Applied {
		return
	}
	after, err := s.Engine.Read(ctx, false)
	var receipt live.Receipt
	var mine bool
	if err == nil {
		receipt, mine, err = s.Policy.IntentReceipt(before, after.State, op, result, time.Now().Unix())
	}
	if err == nil && mine {
		err = s.Receipts.Put(receipt)
	}
	if err != nil {
		logsub.Warnf(logsub.Raft, "receipt of user operation %s (%s) not written: %v", op.RequestID, op.Change.Action, err)
	}
}

func (s Service) execute(c access.Catalog, binding userBinding, r Request, envelope Envelope) Reply {
	reply := Reply{Schema: 1, Code: "denied"}
	if !r.validQuerySelectors() {
		return reply
	}
	now := time.Now().Unix()
	if envelope.Session == nil {
		return reply
	}
	session := *envelope.Session
	policy := s.Policy.Issuer(session.Issuer)
	if session.Key != binding.key || c.VerifySession(session, s.Policy.Cluster, policy, now) != nil || access.VerifyRequest(session, binding.challenge, envelope.Body, envelope.Signature) != nil {
		return reply
	}
	switch r.Method {
	case "service-call", "cd-probe":
		action, tenant := access.CallService, ""
		if q, ok := paramsOf(r, api.CDProbeMethod); ok {
			action, tenant = access.Deploy, q.Tenant
		} else if call, ok := r.serviceCall(); ok {
			tenant = call.Tenant
		} else {
			return reply
		}
		if tenant == "" || c.AuthorizeSession(session, s.Policy.Cluster, policy, now, tenant, action, "") != nil || c.OperationAllowed(session, r.Method) != nil {
			return reply
		}
		return Reply{Schema: 1, Code: "ok"}
	case api.LifecycleTrialMethod.Name:
		q, ok := paramsOf(r, api.LifecycleTrialMethod)
		if !ok || c.AuthorizeSession(session, s.Policy.Cluster, policy, now, q.Tenant, access.ManageServices, "") != nil || c.OperationAllowed(session, r.Method) != nil {
			return reply
		}
		return Reply{Schema: 1, Code: "ok"}
	case "lifecycle-source-stage", "lifecycle-source-recover":
		recover := recoverMethod(r.Method)
		q, ok := r.checkerStage()
		if !ok {
			return reply
		}
		var err error
		if recover {
			err = c.AuthorizeSessionCleanup(session, s.Policy.Cluster, policy, now, q.Tenant, access.ManageServices)
		} else {
			err = c.AuthorizeSession(session, s.Policy.Cluster, policy, now, q.Tenant, access.ManageServices, "")
		}
		if err != nil || !recover && c.OperationAllowed(session, "lifecycle-source-upload") != nil {
			return reply
		}
		return Reply{Schema: 1, Code: "ok"}
	case api.AppPlanStreamMethod.Name:
		q, ok := paramsOf(r, api.AppPlanStreamMethod)
		if !ok || c.AuthorizeSession(session, s.Policy.Cluster, policy, now, q.Tenant, access.Deploy, "") != nil {
			return reply
		}
		return Reply{Schema: 1, Code: "ok"}
	default:
		reply.Code = "unsupported"
	}
	return reply
}

var ErrPrivateState = errors.New("invalid or unavailable private user session state")

// ErrSessionExpired is a saved login that was valid but has expired. Only
// a new login renews it; nothing is refreshed silently.
var ErrSessionExpired = errors.New("your login has expired; run 'sfcli login'")

// explainAppsInvalid names why an apps-book change was found Invalid
// (control.ExplainAppChange on this server's view) and logs it: the reducer
// itself says only "invalid".
func (s Service) explainAppsInvalid(view cluster.View, op control.UserOperation) *api.Refusal {
	why := control.ExplainAppChange(s.Policy, view.State, op)
	if why == "" {
		why = "UNKNOWN"
	}
	logsub.Warnf(logsub.CD, "app change %s (%s) invalid: reason=%s", op.Change.Action, op.RequestID, why)
	// The log names the app; the person is told only the check, since the
	// failing app may be in a tenant this session cannot read.
	var codes []string
	for _, word := range strings.Fields(why) {
		if !strings.Contains(word, "=") {
			codes = append(codes, word)
		}
	}
	check := strings.Join(codes, " ")
	r := api.Refusal{Code: api.RefuseAppsInvalid, Reason: "the apps book fails check " + check + "; the server log names the app", Target: &api.RefusalTarget{Book: control.AppsKey}}
	if !r.Valid() {
		r.Reason = ""
	}
	return &r
}
