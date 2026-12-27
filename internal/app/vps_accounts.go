// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/vps"
)

// sealProviderCredential seals a provider key for put-provider-account
// (devel/design/provider-accounts.md §2). Only a current voter holding the
// cluster master key can do it; the plain key is cleared by the caller and
// never written anywhere here.
func (r *Runtime) sealProviderCredential(ctx context.Context, session access.Session, q userauth.ProviderCredentialInput) (vps.SealedCredential, error) {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.reports == nil {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local || r.controlPolicy.ProviderAccountsAllowed(view.State, session, time.Now().Unix(), control.PutProviderAccountAction) != nil {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(r.commandIdentity().Public) {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	master, err := r.certificateMaster()
	if err != nil {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	key, err := vps.DeriveKey(master, q.Account)
	clear(master)
	if err != nil {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	defer clear(key)
	c := vps.Credential{AccessKey: string(q.AccessKey), SecretKey: string(q.SecretKey)}
	if _, ok := vps.Lookup(q.Vendor); ok {
		// A VPS vendor's key gets a fresh account SSH key, made here and
		// sealed with it, for servers installed over SSH
		// (devel/design/vps-nodes.md §4).
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return vps.SealedCredential{}, sfcp.ErrAdmission
		}
		c.SSHSeed = hex.EncodeToString(seed)
		clear(seed)
	}
	if control.ProviderACMEVendor(q.Vendor) {
		// An ACME account key is made here too; the web registers it
		// with the CA the first time it borrows it.
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return vps.SealedCredential{}, sfcp.ErrAdmission
		}
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			return vps.SealedCredential{}, sfcp.ErrAdmission
		}
		c.AccountKey = hex.EncodeToString(der)
		clear(der)
	}
	return vps.Seal(r.controlPolicy.Cluster, q.Account, q.Request, c, key, r.commandIdentity().Private)
}

// lendProviderKey opens a DNS or ACME key for the web (§4): a voter, an
// account with that feature on, and either a session whose credential lists
// borrow-provider-key or a person's session the web's borrow key vouches
// for (§4.1, control.ProviderKeyLoanAllowed). Each loan is recorded in this voter's event log, never the key.
func (r *Runtime) lendProviderKey(ctx context.Context, session access.Session, q userauth.ProviderKeyRequest) (userauth.ProviderKey, error) {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.reports == nil || !q.Valid() {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	now := time.Now()
	if err != nil || view.Local {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	var carrier *control.ProviderKeyCarrierProof
	if c := q.Carrier; c != nil {
		carrier = &control.ProviderKeyCarrierProof{PublicKey: c.PublicKey, At: c.At, Signature: c.Signature, Window: int64(userauth.ProviderKeyCarrierWindow / time.Second),
			Message: userauth.ProviderKeyCarrierMessage(r.controlPolicy.Cluster, session, q, c.At)}
	}
	loan, err := r.controlPolicy.ProviderKeyLoanAllowed(view.State, session, now.Unix(), q.Feature, q.Purpose, q.Tenant, carrier)
	if err != nil {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(r.commandIdentity().Public) {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	accounts, err := r.controlPolicy.ProviderAccounts(view.State)
	if err != nil {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	account, ok := accounts.Account(q.Account)
	if !ok || !account.Has(q.Feature) {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	cred, err := r.vpsCredential(control.VPSAccount{Name: account.Name, Credential: account.Credential})
	if err != nil {
		return userauth.ProviderKey{}, sfcp.ErrAdmission
	}
	public := account.Public(accounts.Uses)
	out := userauth.ProviderKey{Account: account.Name, Feature: q.Feature, Revision: accounts.Revision, ExpiresAt: now.Add(userauth.ProviderKeyLifetime).Unix(),
		AccessKey: []byte(cred.AccessKey), SecretKey: []byte(cred.SecretKey), Public: &public}
	if q.Feature == control.ProviderACME {
		der, err := hex.DecodeString(cred.AccountKey)
		if err != nil || len(der) == 0 {
			out.Clear()
			return userauth.ProviderKey{}, sfcp.ErrAdmission
		}
		out.AccountKey = der
	}
	r.recordProviderKeyLent(session, q, loan, now)
	return out, nil
}

// recordProviderKeyLent: Actor and Code are the session that asked (the
// person, for a carried loan). For a carried loan Reason names the carrier
// ("carrier <user>/<credential>") and the tenant asked through, if any.
func (r *Runtime) recordProviderKeyLent(session access.Session, q userauth.ProviderKeyRequest, loan control.ProviderKeyLoan, now time.Time) {
	if r.events == nil {
		return
	}
	user, credential := session.User, session.Credential
	if len(user) > 63 {
		user = user[:63]
	}
	if len(credential) > 96 {
		credential = credential[:96]
	}
	at := uint64(now.UnixMilli())
	e := eventlog.Event{Kind: "provider-key-lent", Scope: "node", At: at, Target: eventlog.Target{Node: r.Engine().ObservedNodeID()},
		Detail: eventlog.Detail{Actor: user, Code: credential, Resource: q.Account, State: q.Feature, Operation: q.Purpose}}
	if loan.CarrierUser != "" {
		reason := "carrier " + loan.CarrierUser + "/" + loan.CarrierCredential
		if q.Tenant != "" {
			reason += " tenant " + q.Tenant
		}
		if len(reason) > 200 {
			reason = reason[:200]
		}
		e.Detail.Reason = reason
	}
	if _, err := r.events.Append("provider-key/"+q.Account+"/"+q.Feature+"/"+strconv.FormatUint(at, 10), e, at); err != nil {
		logsub.Warnf(logsub.Members, "provider key loan event: account=%s feature=%s error=%v", q.Account, q.Feature, err)
	}
}

// readVPSOffer reads an account's live catalogue for the "new VPS node"
// form. It needs the same authority as create-vps-node and a voter that can
// open the key; nothing is written.
func (r *Runtime) readVPSOffer(ctx context.Context, session access.Session, q control.VPSOfferQuery) (control.VPSOffer, error) {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.reports == nil || !q.Valid() {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local || r.controlPolicy.VPSAllowed(view.State, session, time.Now().Unix(), "create-vps-node") != nil {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(r.commandIdentity().Public) {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	accounts, err := r.controlPolicy.VPSAccounts(view.State)
	if err != nil {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	account, ok := accounts.Account(q.Account)
	if !ok {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	vendor, ok := vps.LookupManaged(account.Vendor)
	if !ok {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	cred, err := r.vpsCredential(account)
	if err != nil {
		return control.VPSOffer{}, sfcp.ErrAdmission
	}
	p := vendor.New(cred, r.vps.env)
	offer, err := readVPSOffer(ctx, p, q, time.Now())
	if err != nil && vps.KindOf(err) != "" {
		// the refusal says the vendor's code and, for a refused address,
		// which address this voter calls from
		why := vps.Describe(ctx, account.Vendor, p, err) + " (asked from node " + r.installation.record.Root.Self.ID + ")"
		logsub.Warnf(logsub.Members, "vps account %s catalogue: %s", q.Account, why)
		return control.VPSOffer{}, &vps.Refused{Class: vps.FailureCode(err), Reason: why, Err: err}
	}
	return offer, err
}

func readVPSOffer(ctx context.Context, p vps.ManagedProvider, q control.VPSOfferQuery, now time.Time) (control.VPSOffer, error) {
	out := control.VPSOffer{Account: q.Account, At: now.Unix()}
	var err error
	if out.Zones, err = p.Zones(ctx); err != nil {
		return control.VPSOffer{}, err
	}
	if out.Images, err = p.Images(ctx, q.Zone); err != nil {
		return control.VPSOffer{}, err
	}
	fq := q.Flavors
	if q.Zone != "" && len(fq.Zones) == 0 {
		fq.Zones = []string{q.Zone}
	}
	if out.Flavors, err = p.Flavors(ctx, fq); err != nil {
		return control.VPSOffer{}, err
	}
	if out.SSHKeys, err = p.SSHKeys(ctx); err != nil {
		return control.VPSOffer{}, err
	}
	if out.Scripts, err = p.Scripts(ctx); err != nil {
		return control.VPSOffer{}, err
	}
	return out, nil
}
