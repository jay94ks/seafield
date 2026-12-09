// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// nodeRequestAllowed filters the USER ingress/relay role, not Raft voting or
// the user's authority. Every permitted request still passes the existing
// session/challenge/current-role/CAS checks. An isolated consensus leader may
// serve a request attested by an active ingress; its own ingress is recovery.
func (s Service) nodeRequestAllowed(view state.State, catalog access.Catalog, request Request, envelope Envelope) bool {
	members, err := s.Policy.Members(view)
	if err != nil {
		return false
	}
	knownOriginal := false
	if rule, typed := methodRules[request.Method]; typed && rule.admit != nil {
		if p, ok := rule.decode(request.Params); ok {
			knownOriginal = rule.admit(s, view, p)
		}
	}
	return nodeIngressAllowed(s.Self.Public, members, catalog, request, envelope, knownOriginal)
}

func nodeIngressAllowed(self [32]byte, members membership.Directory, catalog access.Catalog, request Request, envelope Envelope, knownOriginal bool) bool {
	if !members.MemberKey(self) {
		return false
	}
	switch request.Method {
	case "challenge", "credential-challenge", "login", "credential-login":
		return nodeSessionIssuer(self, members)
	}
	if envelope.Relay != nil {
		if !members.MemberKey(envelope.Relay.Node) {
			return false
		}
		if members.WorkKey(envelope.Relay.Node) {
			return true
		}
	} else if members.WorkKey(self) {
		return true
	}
	rule, typed := methodRules[request.Method]
	// knownOriginal is only set for a rule with admit.
	return typed && (rule.ingress || knownOriginal)
}

// memberIngressAdmits is the admission of the streams that any member
// serves (image-content, container-exec-status): this server is a member,
// and so is the member that relayed the request.
func memberIngressAdmits(self [32]byte, members membership.Directory, envelope Envelope) bool {
	return members.MemberKey(self) && (envelope.Relay == nil || members.MemberKey(envelope.Relay.Node))
}

// memberIngressAllowed is memberIngressAdmits over view's membership.
func (s Service) memberIngressAllowed(view state.State, envelope Envelope) bool {
	members, err := s.Policy.Members(view)
	return err == nil && memberIngressAdmits(s.Self.Public, members, envelope)
}

// workIngressAdmits is the admission of the streams that serve only working
// servers (change-watch, node-shell-open): this server is a member, and the
// server the user reached (a relaying member, else this one) holds a work
// key. It is what a Request name without its own rule got in
// nodeIngressAllowed; the streams no longer borrow such a name.
func workIngressAdmits(self [32]byte, members membership.Directory, envelope Envelope) bool {
	if !members.MemberKey(self) {
		return false
	}
	if envelope.Relay != nil {
		return members.MemberKey(envelope.Relay.Node) && members.WorkKey(envelope.Relay.Node)
	}
	return members.WorkKey(self)
}

// operationIngressAllowed is the admission a submit of op would get
// (operationAdmit), for a stream that carries an accepted operation's
// origin instead of a Request.
func (s Service) operationIngressAllowed(view state.State, op control.UserOperation, envelope Envelope) bool {
	members, err := s.Policy.Members(view)
	if err != nil || !members.MemberKey(s.Self.Public) {
		return false
	}
	if workIngressAdmits(s.Self.Public, members, envelope) {
		return true
	}
	if envelope.Relay != nil && !members.MemberKey(envelope.Relay.Node) {
		return false
	}
	return operationAdmit(s, view, api.OperationParams{Operation: op})
}

// workIngressAllowed is workIngressAdmits over view's membership.
func (s Service) workIngressAllowed(view state.State, envelope Envelope) bool {
	members, err := s.Policy.Members(view)
	return err == nil && workIngressAdmits(s.Self.Public, members, envelope)
}

func (s Service) nodeLoginAllowed(view state.State, catalog access.Catalog, user string) bool {
	members, err := s.Policy.Members(view)
	return err == nil && nodeLoginKeyAllowed(s.Self.Public, members, catalog, user)
}

func nodeLoginKeyAllowed(self [32]byte, members membership.Directory, _ access.Catalog, _ string) bool {
	return nodeSessionIssuer(self, members)
}

func nodeSessionIssuer(self [32]byte, members membership.Directory) bool {
	for _, key := range members.SessionIssuers() {
		if key == self {
			return true
		}
	}
	return false
}

func (s Service) nodeSecretAllowed(view state.State, request SecretRequest) bool {
	members, err := s.Policy.Members(view)
	if err != nil || !members.MemberKey(s.Self.Public) {
		return false
	}
	if request.Mode == "certificate" {
		return members.WorkKey(s.Self.Public) || request.Certificate != nil && request.Certificate.Recover
	}
	if request.Mode == "provider-credential" || request.Mode == "provider-key" {
		return members.VoterKey(s.Self.Public)
	}
	if members.WorkKey(s.Self.Public) || request.Mode == "recover" {
		return true
	}
	return request.Mode == "approve" && acceptedNodeApproval(view, request.Origin, request.Selection)
}

func acceptedNodeApproval(view state.State, origin *control.UserOperation, selection *control.AppApprovalSelection) bool {
	if origin == nil {
		return false
	}
	command, err := origin.SignedCommand()
	if err != nil {
		return false
	}
	acceptedMove := origin.Change.Action == "begin-volume-move" && command.Key == control.VolumesKey && selection == nil
	acceptedSync := origin.Change.Action == "begin-app" && command.Key == control.AppsKey && selection != nil && selection.Valid() && selection.Operation != ""
	if !acceptedMove && !acceptedSync {
		return false
	}
	result, found := view.LookupResult(command)
	// This is only local ingress admission. VaultApprovalPermit still
	// joins the exact accepted operation, current target and current grants.
	return found && result.Code == state.Applied
}
