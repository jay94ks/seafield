// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vps"
)

var ErrApprovalUnknown = errors.New("original approval submission outcome unknown")

// SecretRequest exists only on the dedicated sensitive input purpose. It is
// never a UserOperation, metadata document, raft payload, or retained intent.
// Its public ID names an already committed/dispatched original provider write.
type SecretRequest struct {
	Certificate        *CertificateInput             `json:",omitempty"`
	ProviderCredential *ProviderCredentialInput      `json:",omitempty"`
	ProviderKey        *ProviderKeyRequest           `json:",omitempty"`
	Selection          *control.AppApprovalSelection `json:",omitempty"`
	Schema             uint8
	Realm, ID, Mode    string
	Nonce              [32]byte
	Values             map[string][]byte `json:",omitempty"`
	// Adopt replaces Values for a secret adopted from an export: the voter
	// opens the sealed box itself with the cluster's import key, so no
	// plaintext passes through the client.
	Adopt    *SecretAdopt           `json:",omitempty"`
	Target   *secrets.Target        `json:",omitempty"`
	Password []byte                 `json:",omitempty"`
	Origin   *control.UserOperation `json:",omitempty"`
}

// SecretAdopt is the sealed value of one exported secret, one box per voter of
// the import window. The voter that answers opens its own box against the AAD
// of (Kind, OldID, Data, BundleID, window) and its own seal key's public half,
// so the box opens only for its own item in its own bundle and window.
type SecretAdopt struct {
	Kind, OldID, BundleID string
	// OldRevision is the item's revision in the export, set only for the value of
	// a replacing export (the second import): the voter's recomputed digest uses
	// it, and the write's id has to be the one the digest names.
	OldRevision   uint64 `json:",omitempty"`
	ImportCluster [32]byte
	ImportEpoch   uint64
	Data          []byte
	Boxes         []exportbundle.Box
	// Tag is the item's content tag: the boxes open only under it.
	Tag string `json:",omitempty"`
}

// validBoxes bounds the boxes of an adoption request: a window and at least
// one box, each of a size one value can have.
func validBoxes(cluster [32]byte, epoch uint64, boxes []exportbundle.Box) bool {
	if cluster == ([32]byte{}) || epoch == 0 || len(boxes) == 0 || len(boxes) > exportbundle.MaxBoxes {
		return false
	}
	for _, b := range boxes {
		if len(b.Sealed) == 0 || len(b.Sealed) > exportbundle.MaxAdoptBox {
			return false
		}
	}
	return true
}

func validSecretAdopt(a SecretAdopt) bool {
	return a.Kind == "secrets" && a.OldID != "" && len(a.OldID) <= 256 && a.BundleID != "" && len(a.BundleID) <= 128 && len(a.Data) > 0 && len(a.Data) <= exportbundle.MaxAdoptData["secrets"] && validBoxes(a.ImportCluster, a.ImportEpoch, a.Boxes)
}

func validSecretRequest(q SecretRequest) bool {
	if q.ProviderCredential != nil || q.Mode == "provider-credential" {
		return q.Schema == 1 && q.Nonce != ([32]byte{}) && q.Mode == "provider-credential" && q.ProviderCredential != nil && q.Adopt == nil && validProviderCredentialInput(*q.ProviderCredential) && q.ID == q.ProviderCredential.Request && q.ProviderKey == nil && q.Certificate == nil && q.Realm == "" && q.Values == nil && q.Target == nil && q.Password == nil && q.Origin == nil && q.Selection == nil
	}
	if q.ProviderKey != nil || q.Mode == "provider-key" {
		return q.Schema == 1 && q.Nonce != ([32]byte{}) && q.Mode == "provider-key" && q.ProviderKey != nil && q.Adopt == nil && q.ProviderKey.Valid() && q.ID != "" && len(q.ID) <= 128 && q.Certificate == nil && q.Realm == "" && q.Values == nil && q.Target == nil && q.Password == nil && q.Origin == nil && q.Selection == nil
	}
	if q.Certificate != nil || q.Mode == "certificate" {
		return q.Schema == 1 && q.Nonce != ([32]byte{}) && q.Mode == "certificate" && q.Certificate != nil && q.Adopt == nil && validCertificateInput(*q.Certificate) && q.ID == q.Certificate.Request && q.Realm == "" && q.Values == nil && q.Target == nil && q.Password == nil && q.Origin == nil && q.Selection == nil
	}
	if q.Selection != nil && (q.Origin == nil || !q.Selection.Valid()) {
		return false
	}
	if q.Mode == "approve" {
		return q.Schema == 1 && q.Nonce != ([32]byte{}) && q.Target != nil && q.ID == q.Target.ApprovalID && q.Realm == q.Target.Realm && q.Values == nil && q.Adopt == nil && len(q.Password) <= 1024
	}
	if q.Target != nil || q.Password != nil || q.Origin != nil || q.Selection != nil {
		return false
	}
	if q.Schema != 1 || q.Nonce == ([32]byte{}) || q.ID == "" || q.Mode != "execute" && q.Mode != "recover" || q.Mode == "recover" && q.Values != nil || len(q.Values) > 128 {
		return false
	}
	if q.Adopt != nil {
		return q.Mode == "execute" && q.Values == nil && validSecretAdopt(*q.Adopt)
	}
	total := 0
	for key, value := range q.Values {
		if key == "" || len(key) > 128 {
			return false
		}
		total += len(value)
	}
	return total <= 16<<10 && (q.Mode != "execute" || len(q.Values) > 0)
}
func (s Service) secretInput(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame) error {
	defer clear(frame.Fields[0].Value)
	if frame.Kind != 1 || frame.Purpose != sfcp.SecretInput || s.VaultWriter == nil && s.VaultApprover == nil && s.CertificateWriter == nil && s.ProviderCredentialSealer == nil && s.ProviderKeyLender == nil {
		return sfcp.ErrAdmission
	}
	var envelope Envelope
	if strict(frame.Fields[0].Value, &envelope) != nil {
		return sfcp.ErrFrame
	}
	defer clear(envelope.Body)
	var q SecretRequest
	if strict(envelope.Body, &q) != nil {
		return sfcp.ErrFrame
	}
	defer func() {
		for _, value := range q.Values {
			clear(value)
		}
		clear(q.Password)
		if q.Adopt != nil {
			for _, b := range q.Adopt.Boxes {
				clear(b.Sealed)
			}
		}
		if q.Certificate != nil {
			clear(q.Certificate.Chain)
			clear(q.Certificate.Key)
		}
		if q.ProviderCredential != nil {
			clear(q.ProviderCredential.AccessKey)
			clear(q.ProviderCredential.SecretKey)
		}
	}()
	if q.Mode == "certificate" || q.Mode == "provider-credential" || q.Mode == "provider-key" {
		if err := streamEOF(stream); err != nil {
			return err
		}
	}
	digest := sha256.Sum256(frame.Fields[0].Value)
	reply := Reply{Schema: 1, Code: "denied", Node: s.Self.Actor()}
	var out SecretReply
	verified := bytes.Equal(digest[:], frame.Fields[1].Value) && envelope.Relay == nil && envelope.Session != nil && envelope.Session.Key == [32]byte(conn.Peer().Key) && validSecretRequest(q) && access.VerifyRequest(*envelope.Session, conn.Challenge(), envelope.Body, envelope.Signature) == nil
	if !verified {
		logsub.Warnf(logsub.Vault, "secret input %s/%s (%s) refused: the signed request did not verify on this connection", q.Realm, q.ID, q.Mode)
	}
	if verified {
		var view cluster.View
		var err error
		if q.Mode == "certificate" || q.Mode == "provider-credential" || q.Mode == "provider-key" {
			// Keep private input on this exact provider. Freshness comes from
			// the quorum status receipt and this provider's durable prefix,
			// rather than forwarding certificate material to the leader.
			view, err = s.authenticationView(ctx)
			if err == nil && view.Local {
				err = sfcp.ErrAdmission
			}
		} else {
			view, err = s.Engine.Read(ctx, false)
		}
		if allowed := err == nil && (s.Enabled == nil || s.Enabled(view.State)) && s.nodeSecretAllowed(view.State, q); !allowed {
			// Names only: the realm, the write ID and the mode. A refusal here is
			// before any provider call, so it is also never an unknown write.
			logsub.Warnf(logsub.Vault, "secret input %s/%s (%s) refused on this node: view error %v, enabled %v, node allowed %v", q.Realm, q.ID, q.Mode, err, err == nil && (s.Enabled == nil || s.Enabled(view.State)), err == nil && s.nodeSecretAllowed(view.State, q))
			raw, marshalErr := json.Marshal(reply)
			if marshalErr != nil {
				return marshalErr
			}
			return sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.SecretInput, Kind: 2, Request: frame.Request, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}})
		}
		if q.Mode == "provider-credential" && s.ProviderCredentialSealer != nil {
			v, err := s.ProviderCredentialSealer(ctx, *envelope.Session, *q.ProviderCredential)
			if err == nil {
				reply.Code = "ok"
				out.ProviderCredential = &v
			} else {
				reply.Code = "denied"
			}
		} else if q.Mode == "provider-key" && s.ProviderKeyLender != nil {
			v, err := s.ProviderKeyLender(ctx, *envelope.Session, *q.ProviderKey)
			if err == nil {
				reply.Code = "ok"
				out.ProviderKey = &v
			} else {
				reply.Code = cluster.ReplyDenied
			}
		} else if q.Mode == "certificate" && s.CertificateWriter != nil {
			v, err := s.CertificateWriter(ctx, *envelope.Session, *q.Certificate)
			if err == nil {
				reply.Code = "ok"
				out.Certificate = &v
			} else if errors.Is(err, access.ErrConflict) || errors.Is(err, certstore.ErrConflict) {
				reply.Code = "conflict"
			} else if errors.Is(err, access.ErrDenied) || errors.Is(err, sfcp.ErrAdmission) || errors.Is(err, certstore.ErrCertificate) {
				reply.Code = cluster.ReplyDenied
			} else {
				reply.Code = cluster.ReplyUnknown
			}
		} else if q.Mode == "approve" && s.VaultApprover != nil {
			source, err := conn.CredentialSource()
			if err == nil {
				approval, err := s.VaultApprover(ctx, *envelope.Session, q, source)
				if err == nil {
					reply.Code = "ok"
					out.VaultApproval = &approval
				} else if errors.Is(err, ErrApprovalUnknown) {
					reply.Code = cluster.ReplyUnknown
				}
			}
		} else if q.Mode != "approve" && s.VaultWriter != nil {
			observation, err := s.VaultWriter(ctx, *envelope.Session, q)
			if observation.Operation != 0 {
				out.VaultObservation = &observation
			}
			if err == nil {
				reply.Code = "ok"
			} else if observation.Operation != 0 {
				reply.Code = cluster.ReplyUnknown
			}
		}
	}
	if out != (SecretReply{}) {
		data, err := json.Marshal(out)
		if out.ProviderKey != nil {
			out.ProviderKey.Clear()
		}
		if err != nil {
			return err
		}
		reply.Data = data
		defer clear(data)
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.SecretInput, Kind: 2, Request: frame.Request, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}})
}

// SecretReply is the reply of a secret input request, in Reply.Data. Code
// and Node are the reply's own, filled in by the client.
type SecretReply struct {
	Code               string                    `json:"-"`
	Node               string                    `json:"-"`
	Certificate        *certstore.Certificate    `json:",omitempty"`
	ProviderCredential *vps.SealedCredential     `json:",omitempty"`
	ProviderKey        *ProviderKey              `json:",omitempty"`
	VaultApproval      *secrets.Approval         `json:",omitempty"`
	VaultObservation   *secrets.WriteObservation `json:",omitempty"`
}

// WriteVault never redirects or relays private input. A lost/unknown response
// requires an explicit mode=recover request without private values.
func (c Client) WriteVault(ctx context.Context, target sfcp.Peer, session access.Session, q SecretRequest) (SecretReply, error) {
	if c.Verify(session) != nil {
		return SecretReply{}, sfcp.ErrAdmission
	}
	q.Schema = 1
	if _, err := rand.Read(q.Nonce[:]); err != nil {
		return SecretReply{}, err
	}
	if !validSecretRequest(q) {
		return SecretReply{}, sfcp.ErrAdmission
	}
	body, err := json.Marshal(q)
	if err != nil {
		return SecretReply{}, err
	}
	defer clear(body)
	reply, _, err := c.exchangePurpose(ctx, target, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
	}, false, 1, sfcp.SecretInput)
	var out SecretReply
	if len(reply.Data) != 0 && lenient(reply.Data, &out) != nil {
		return SecretReply{}, sfcp.ErrFrame
	}
	out.Code, out.Node = reply.Code, reply.Node
	return out, err
}

func (c Client) ApproveVault(ctx context.Context, target sfcp.Peer, session access.Session, want secrets.Target, password []byte) (SecretReply, error) {
	return c.WriteVault(ctx, target, session, SecretRequest{Realm: want.Realm, ID: want.ApprovalID, Mode: "approve", Target: &want, Password: password})
}
