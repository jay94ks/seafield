// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
)

var (
	_ = defineRouteIf(api.SubmitMethod, operationAdmit)
	_ = defineRoute(api.ResultMethod, true)
	_ = defineRouteIf(api.ResumeMethod, operationAdmit)
)

// operationMethod names the operation method r calls, with its decoded
// operation; false for any other request.
func operationMethod(r Request) (string, control.UserOperation, bool) {
	switch r.Method {
	case api.SubmitMethod.Name, api.ResultMethod.Name, api.ResumeMethod.Name:
	default:
		return "", control.UserOperation{}, false
	}
	rule, typed, ok := r.typedMethod()
	if !typed || !ok {
		return "", control.UserOperation{}, false
	}
	p, _ := rule.decode(r.Params)
	return r.Method, p.(api.OperationParams).Operation, true
}

// operationAdmit lets a member that runs no workloads take an operation
// whose receipt it already holds (its original stays queryable), or one
// whose action only winds work down (operationIngressAction).
func operationAdmit(s Service, view state.State, p api.OperationParams) bool {
	if command, err := control.EntryCommand(p.Operation); err == nil {
		if _, known := s.Policy.LookupOperationResult(view, p.Operation, command); known {
			return true
		}
	}
	return operationIngressAction(p.Operation)
}

// ingressActions only stop, drain, retire, cancel or recover work, so an
// isolated or ingress-only server may still take them.
var ingressActions = []string{
	"close-node-shell", "revoke-node-key", "begin-tenant-retirement", "finish-tenant-retirement", "drain-node", "demote-node", "isolate-node", "restore-node", "remove-node", "force-remove-node", "resume-node-operation", "rotate-node-operations",
	"down-app", "resume-app-retirement", "resume-app-step", "pause-app-cd", "abandon-app-sync", "rotate-app-history",
	"drain-network", "leave-tun-network", "fence-network-change", "cancel-network-change", "withdraw-route", "drain-reservation", "release-reservation",
	"cancel-volume-create", "unregister-fixed-volume", "delete-volume", "delete-retained-volume", "cancel-volume-backup", "delete-volume-backup", "cancel-volume-restore", "cancel-volume-move", "release-volume",
	"cancel-image-build", "delete-image-build-job", "delete-build-version", "abort-build-zip-upload", "delete-build-context", "delete-image-build-policy", "stop-registry", "delete-registry", "drain-node-storage", "remove-node-storage",
	"vault-observe-write", "vault-publish-write", "vault-abandon-write", "vault-revoke", "vault-retire", "vault-revoke-approval", "vault-rotate-writes",
	"retire-lifecycle-script", "delete-lifecycle-script", "disable-credential", control.DeleteCompatCredentialAction, "revoke-session", "rotate-ledger", "cluster-backup",
	// Explicit evacuation uses the same signed move, owner fence and active
	// target checks; it grants no general deployment admission.
	"begin-volume-move", "commit-volume-move",
}

func init() {
	// An action name here that no reducer routes would admit nothing and
	// hide a rename; refuse to start instead (R09 9a, R18). The action
	// names come from the control books (Book.Actions), and from CommandKey
	// for the ledger window (rotate-ledger), which has no book.
	for _, action := range append(append([]string(nil), ingressActions...), "reconfigure-tun-network", "configure-network-dns") {
		if control.BookAction(action) || control.CommandKey(action) != control.CatalogKey {
			continue
		}
		panic(fmt.Sprintf("user ingress action %q has no control book", action))
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func operationIngressAction(op control.UserOperation) bool {
	if contains(ingressActions, op.Change.Action) {
		return true
	}
	switch op.Change.Action {
	case "reconfigure-tun-network":
		// Empty membership is an explicit final retirement. The shared
		// reducer still requires every original member's fenced closure.
		change, err := schema.Decode[control.NetworkReconfigure](op.Change.Payload)
		return err == nil && len(change.Target.Members) == 0
	case "configure-network-dns":
		change, err := schema.Decode[services.ManagedDNSDefinition](op.Change.Payload)
		return err == nil && !change.Policy.Enabled
	}
	return false
}
