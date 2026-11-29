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
	"github.com/jay94ks/seafield/internal/userauth/api"
	"io"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventbus"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/imagecache"
	"github.com/jay94ks/seafield/internal/loginlog"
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
	Node      string `json:",omitempty"`
	RelayedBy string `json:",omitempty"`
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
	// VPSStatusReader reads the leader's live VPS cost watch.
	VPSStatusReader func(context.Context) (control.VPSStatus, error)
	// OwnedVPSStatusReader reads the leader's owned VPS readings.
	OwnedVPSStatusReader func(context.Context) (control.OwnedVPSStatus, error)
	// OwnedVPSInstancesReader asks the leader for an Owned-vendor account's
	// VMs (attach picker).
	OwnedVPSInstancesReader func(context.Context, string) ([]control.OwnedVPSInstance, error)
	// ClusterBackupMaster returns this voter's cluster master key for a
	// cluster backup; the caller clears it.
	ClusterBackupMaster   func() ([]byte, error)
	IngressObserver       func(context.Context, control.IngressRead) (control.IngressPage, error)
	ServiceCaller         func(context.Context, control.ServiceCallRead) (servicecall.Result, error)
	ServiceCallLimiter    *servicecall.Limiter
	CDProber              func(context.Context, control.CDProbeRead) (deployment.GitProbeResult, error)
	VolumeFiles           VolumeFileRunner
	DNSObserver           func(context.Context, control.NetworkDNSTarget) (control.DNSPolicyView, error)
	NetworkObserver       func(context.Context, control.NetworkReadTarget) (control.NetworkClosureStatus, error)
	NodeDrainPlanner      func(context.Context, cluster.View, access.Session, int64, control.NodeDrainQuery) (control.NodeDrainPlan, error)
	NodeDiagnostics       func(context.Context, control.NodeDiagnosticsRead) (control.NodeDiagnosticsBundle, error)
	NodeLogs              func(context.Context, control.NodeLogsRead) (control.NodeLogsPage, error)
	NodeSfcdLogs          func(context.Context, control.NodeSfcdLogsRead) (control.NodeSfcdLogsPage, error)
	NodeDiskChanger       func(context.Context, control.NodeDiskRead) (control.NodeDiskResult, error)
	LogsClearer           func(context.Context, access.Session, control.LogsClear) ([]control.LogsClearNode, error)
	StoredLogsReader      func(context.Context, access.Session, control.StoredLogsQuery) ([]control.StoredLogsNode, error)
	NodeFirewall          func(context.Context, control.NodeFirewallRead) (control.NodeFirewallResult, error)
	NodeForceProbe        func(context.Context, cluster.View, control.NodeForcePlan) (lifecycle.RemovalProbe, error)
	ImageBuildDraft       func(context.Context, control.ImageBuildDraftCall) (imagebuild.DraftResponse, error)
	ImageBuildGit         func(context.Context, control.ImageBuildGitCall) (imagebuild.GitSaveResponse, error)
	ImageBuildSource      func(context.Context, control.ImageBuildSourceRead) (control.ImageBuildSourceResult, error)
	ImageBuildContent     func(context.Context, control.ImageBuildContentRead) (control.ImageBuildContentPage, error)
	ImageBuildCache       func(context.Context, control.ImageBuildCacheRead) (control.ImageBuildCachePage, error)
	ImageBuildCaches      func(context.Context, access.Session, string, control.ImageBuildQuery, string) (control.ImageBuildPage, error)
	ImageBuildLogs        func(context.Context, control.ImageBuildLogRead) (control.ImageBuildLogPage, error)
	ImageBuildTransfer    func(context.Context, cluster.View, control.ImageBuildIOCall) (control.ImageBuildIOResult, error)
	ImageContent          func(context.Context, control.ImageContentRead) (ImageContentSource, error)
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
	// WantObservations keeps every server's node observations arriving
	// while a watch on report events is open (node-observation-topics.md
	// 2: web and AI readers). Nil when the node has no Topic channel.
	WantObservations       func() (release func())
	NodeShellLifetime      context.Context
	NodeShellOpen          func(context.Context, string) (NodeShellStream, error)
	ContainerLifetime      context.Context
	ContainerPlanner       func(context.Context, control.ContainerSessionPlan) (containerops.Target, error)
	ContainerRunner        func(context.Context, access.Session, containerops.SessionIntent, *ContainerChannel) error
	ContainerExecObserver  func(context.Context, access.Session, containerops.SessionIntent) (containerops.ExecStatus, error)
	ImageCachePlanner      func(context.Context, control.ImageCacheRead) (imagecache.Plan, error)
	ContainerObserver      func(context.Context, control.ContainerRead) (containerops.Result, error)
	ImageResolver          func(context.Context, control.ImageResolveRead) (control.ImageResolveResult, error)
	ExternalRegistryProber func(context.Context, control.ExternalRegistryProbeRead) (json.RawMessage, error)
	Engine                 *cluster.Engine
	Mesh                   *sfcp.Transport
	Self                   *identity.Identity
	Policy                 control.Policy
	// Optional committed policy gate for an existing static root. No credential
	// provider or streaming adapter may run before its activation boundary.
	Enabled               func(state.State) bool
	Credentials           *credentials.Backend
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
			return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
		}
		if _, err := s.binding(conn, frame.Kind, envelope); err != nil {
			return err
		}
		v := localServerVersion()
		v.Features, v.ClusterFeatures = buildinfo.Own.Names(), s.Engine.ClusterFeatures().Names()
		return s.respond(stream, frame, digest, sessionlessReply(v))
	}
	if s.Enabled != nil {
		local, err := s.Engine.Read(ctx, false)
		if err != nil || !s.Enabled(local.State) {
			return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
		}
	}
	if _, typed, ok := request.typedMethod(); !typed || !ok {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	if !request.validCredentialFields(envelope, frame.Kind) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	keyLogin := request.Method == api.ChallengeMethod.Name || request.Method == api.LoginMethod.Name
	binding, err := s.relayBinding(conn, frame.Kind, envelope, keyLogin)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	if frame.Kind == 3 && request.Method == api.EnrollAdminMethod.Name {
		return sfcp.ErrAdmission
	}

	local, err := s.Engine.Read(ctx, false)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	catalog, err := s.Policy.Catalog(local.State)
	if err == nil && (keyLogin || request.Method == api.CredentialChallengeMethod.Name || request.Method == api.CredentialLoginMethod.Name) && !s.nodeLoginAllowed(local.State, catalog, "") {
		// A member that cannot issue sessions (a non-voter, such as a public
		// gateway that only takes connections) relays a private-key login to
		// the leader, which issues the session; the user's proof is bound to
		// the caller's key and this connection, so the relay learns nothing
		// it could reuse. A password or token is never relayed.
		if keyLogin && frame.Kind == 1 {
			return s.respond(stream, frame, digest, s.forwardLogin(ctx, local.State, envelope, binding))
		}
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "not-session-issuer"})
	}
	if err != nil || !s.nodeRequestAllowed(local.State, catalog, request, envelope) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}

	if envelope.Relay != nil && envelope.Relay.ServiceCall != nil && request.Method != api.ServiceCallMethod.Name {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "invalid"})
	}
	// A Git probe consumes credentials installed on this exact provider. It
	// must never become a leader relay with another node's local profiles.
	if request.Method == api.CDProbeMethod.Name && envelope.Relay != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	if request.Method == api.ServiceCallMethod.Name {
		return s.streamServiceCall(ctx, conn, stream, frame, digest, envelope, request, binding)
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
	if request.checkerArtifactRequest() {
		return s.streamCheckerSource(ctx, conn, stream, frame, digest, envelope, request, binding)
	}
	reply := Reply{Schema: 1, Code: "denied"}
	if !request.localMethod() && request.Method != api.CDProbeMethod.Name && !s.Engine.IsLeader() && frame.Kind == 1 && envelope.Session != nil {
		reply = s.forward(ctx, envelope, binding)
		return s.respond(stream, frame, digest, reply)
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
		} else if request.Method == api.CDProbeMethod.Name {
			if reply = s.execute(catalog, binding, request, envelope); reply.Code == "ok" {
				reply = s.cdProbeReply(ctx, view, *envelope.Session, request)
			}
		} else {
			reply = s.typedQuery(ctx, view, catalog, binding, request, envelope)
		}
	}
	return s.respond(stream, frame, digest, reply)
}

func (s Service) respond(stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, reply Reply) error {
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
	out, code := s.operation(ctx, view, c, binding, method, op, envelope)
	addStandaloneExtensionOutcome(&out, op)
	if code == "ok" && out.Result != nil && op.Reason != nil {
		reason := *op.Reason
		out.OperationReason = &reason
	}
	reply := Reply{Schema: 1, Code: code}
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
	command, err := op.Command()
	current := *envelope.Session
	if err != nil || current.User != op.Session.User || current.Key != binding.key || access.VerifyRequest(current, binding.challenge, envelope.Body, envelope.Signature) != nil {
		return denied()
	}
	if method == api.ResultMethod.Name {
		if sameSession(current, op.Session) && op.SelfLogout() {
			_, err = s.Policy.Operation(c, command, true)
		} else {
			err = c.VerifySession(current, s.Policy.Cluster, s.Policy.Issuer(current.Issuer), time.Now().Unix())
		}
		if err != nil || op.VerifyOriginal(s.Policy.Cluster) != nil {
			return denied()
		}
		if result, ok := view.State.LookupResult(command); ok {
			return found(result)
		}
		if view.State.ModuleExpired(command) {
			return api.OperationReply{}, "expired"
		}
		return api.OperationReply{}, "ok"
	}
	if method == api.ResumeMethod.Name {
		now := time.Now().Unix()
		if op.VerifyOriginal(s.Policy.Cluster) != nil || op.At > now+access.MaxClockSkewSeconds || s.Policy.AuthorizeResume(view.State, c, op, current, now) != nil {
			return denied()
		}
		if result, ok := view.State.LookupResult(command); ok {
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
		if !access.Recent(op.At, now, 300) || c.VerifySession(op.Session, s.Policy.Cluster, s.Policy.Issuer(op.Session.Issuer), now) != nil {
			return denied()
		}
	}
	if view.State.ModuleExpired(command) {
		if result, ok := view.State.LookupResult(command); ok {
			return found(result)
		}
		return api.OperationReply{}, "expired"
	}
	if result, ok := view.State.LookupResult(command); ok {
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
	// X10: the features the operation uses go into its entry, outside the
	// user's signature; the leader refuses it while a member lacks them.
	if command.Features, err = s.Policy.CommandFeatures(op); err != nil {
		return denied()
	}
	committed, err := s.Engine.Submit(ctx, command)
	if err != nil {
		if errors.Is(err, cluster.ErrUnknown) {
			return api.OperationReply{}, "unknown"
		}
		return api.OperationReply{}, "unavailable"
	}
	if committed.Result.Code == state.Expired {
		return api.OperationReply{}, "expired"
	}
	if committed.Result.Code == state.LedgerFull {
		return api.OperationReply{}, "ledger-full"
	}
	out, code := found(committed.Result)
	out.RootRevision = committed.Result.Revision
	return out, code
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
