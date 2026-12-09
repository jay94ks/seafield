// SPDX-License-Identifier: Apache-2.0

package userauth

import "github.com/jay94ks/seafield/internal/userauth/api"

// These checks only constrain request shape. Authentication, current authority,
// quorum/CAS and effects stay at their existing service boundaries.
func (r Request) checkerArtifactRequest() bool {
	return r.Method == api.CheckerSourceStageMethod.Name || r.Method == api.CheckerSourceRecoverMethod.Name
}

func (r Request) credentialRequest() bool {
	return r.Method == api.CredentialChallengeMethod.Name || r.Method == api.CredentialLoginMethod.Name ||
		r.Method == api.RecoveryChallengeMethod.Name || r.Method == api.RecoveryAnswerMethod.Name || r.Method == api.RecoveryApproveMethod.Name
}

func (r Request) validCredentialFields(envelope Envelope, kind uint8) bool {
	if r.initialCredentialRequest() || r.compatPasswordRequest() || r.Method == api.RecoveryCardNewMethod.Name {
		return kind == 1 && envelope.Session != nil && envelope.Relay == nil
	}
	if r.credentialRequest() {
		return envelope.Session == nil && kind == 1
	}
	return true
}

// execute is also called directly by in-process consumers/tests. Keep its
// narrower selector checks separate from the transport's required-field gate.
func (r Request) validQuerySelectors() bool {
	if r.lifecycleEditorRequest() || r.checkerArtifactRequest() {
		_, ok := r.checkerStage()
		return ok
	}
	if r.Method == api.ServiceCallMethod.Name {
		_, ok := r.serviceCall()
		return ok
	}
	if r.Method == api.CDProbeMethod.Name {
		_, ok := paramsOf(r, api.CDProbeMethod)
		return ok
	}
	if r.Method == api.AppPlanStreamMethod.Name {
		_, ok := paramsOf(r, api.AppPlanStreamMethod)
		return ok
	}
	return true
}
