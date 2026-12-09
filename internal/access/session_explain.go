// SPDX-License-Identifier: Apache-2.0

package access

import "crypto/ed25519"

// Session refusal kinds, for ExplainSession. userauth/api turns them into
// reply codes.
const (
	SessionInvalid            = "invalid"
	SessionRevoked            = "revoked"
	SessionExpired            = "expired"
	SessionInFuture           = "in-future"
	SessionAccountChanged     = "account-changed"
	SessionCredentialDisabled = "credential-disabled"
	SessionApprovalNeeded     = "approval-needed"
)

// ExplainSession says which check VerifySession refused s on, after it
// refused (devel/design/diagnostics.md C2). Nothing beyond "invalid" is
// said until the issuer's signature on s verifies, so a made-up session
// learns nothing about accounts. skew is IssuedAt - now in seconds for
// SessionInFuture.
func (c Catalog) ExplainSession(s Session, cluster [32]byte, issuer Issuer, now int64) (kind string, skew int64) {
	if s.Schema != 1 || s.Cluster != cluster || cluster == ([32]byte{}) || !issuer.Enabled || issuer.Key == ([32]byte{}) || s.Issuer != issuer.Key || issuer.Epoch == 0 || s.IssuerEpoch != issuer.Epoch || !ed25519.Verify(ed25519.PublicKey(issuer.Key[:]), SessionBytes(s), s.Signature) {
		return SessionInvalid, 0
	}
	if _, revoked := c.revocations[memberKey(s.User, s.ID)]; revoked {
		return SessionRevoked, 0
	}
	if s.IssuedAt > now+c.ClockSkew() {
		return SessionInFuture, s.IssuedAt - now
	}
	if s.ExpiresAt <= now {
		return SessionExpired, 0
	}
	u, ok := c.users[s.User]
	if !ok || !u.Enabled || c.authRevision(u) != s.AccountRevision {
		return SessionAccountChanged, 0
	}
	if _, live := c.sessionCredential(u, s.Credential, s.AccountRevision, s.CredentialRevision); live {
		if c.nodeCLI.DisableNodeCLIOperation && c.VerifyManagementApproval(s) != nil || s.Approval != nil && c.VerifySessionApproval(s) != nil {
			return SessionApprovalNeeded, 0
		}
		return SessionInvalid, 0
	}
	return SessionCredentialDisabled, 0
}
