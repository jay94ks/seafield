// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// adoptSender is what the import needs of the new cluster. The real one is a
// session; tests use a fake.
type adoptSender interface {
	// Adopted reads what the cluster has adopted of a kind, by old ID.
	Adopted(ctx context.Context, kind string) (map[string]exportbundle.Adopted, error)
	// Change sends one adopt-* change and returns its result's refusal code
	// ("" when it applied). An error means the outcome is not known to be a
	// plain refusal.
	Change(action string, a exportbundle.Adoption) (reasonCode, reason string, err error)
	// Credential stores one sealed verifier. already says it was there.
	Credential(ctx context.Context, q api.AdoptCredentialQuery) (already bool, err error)
	// Certificate asks the leader to open one exported certificate and prepare
	// its record (nothing is in Raft yet).
	Certificate(ctx context.Context, q api.AdoptCertificateQuery) (certstore.CertRecord, error)
	// PutCertificate commits a prepared record as create-cert-record under
	// the same request id. A refusal is returned as its code and reason.
	PutCertificate(request string, rec certstore.CertRecord) (reasonCode, reason string, err error)
	// Start sends the ordinary start-registry for an adopted hosted registry
	// (expected revision 1, the revision it was adopted at). started is false
	// when the registry has moved past that revision already (it was started or
	// edited since), which is not an error.
	Start(tenant, id string) (started bool, err error)
}

// adoptActions maps a bundle kind to the control action that adopts it. A kind
// not listed here has no adopt command in this build: the import stops at its
// first item and says so, never skipping it.
var adoptActions = map[string]string{
	"tenants": control.AdoptTenantAction,
	"storage": control.AdoptStorageAction,
	"users":   control.AdoptUserAction,
	"group":   control.AdoptGroupAction,
	"nodes":   control.AdoptNodeAction,
	// registries: the hosted action; an external one switches in Adopt.
	"registries": control.AdoptRegistryAction,
}

// importTarget is the new cluster as exportbundle.Import drives it: every item
// is adopted (never created) by its kind's adopt-* command. A refusal that
// says the same export was adopted before (ADOPT_ALREADY) is success.
// Kinds outside only are neither read nor written, so a partial import
// (--only) is not told that what it left alone is "adopted but not in this
// bundle".
type importTarget struct {
	send adoptSender
	only []string
	warn func(string)
}

func (t importTarget) selected(kind string) bool {
	return len(t.only) == 0 || slices.Contains(t.only, kind)
}

func (t importTarget) Adopted(ctx context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	if !t.selected(kind) || kind == "user-credentials" {
		// The new cluster keeps no per-credential adopted record to read; a
		// repeat answers Already.
		return nil, nil
	}
	return t.send.Adopted(ctx, kind)
}

func (t importTarget) Adopt(ctx context.Context, a exportbundle.Adoption) (string, error) {
	if !t.selected(a.Kind) {
		return "", fmt.Errorf("the kind %s is not part of this import (--only)", a.Kind)
	}
	if a.Kind == "user-credentials" {
		if _, err := t.send.Credential(ctx, api.AdoptCredentialQuery{OldID: a.OldID, BundleID: a.BundleID, Data: a.Data, Sealed: a.Sealed}); err != nil {
			return "", err
		}
		return a.OldID, nil
	}
	if a.Kind == "certs" {
		return t.adoptCertificate(ctx, a)
	}
	action, ok := adoptActions[a.Kind]
	if a.Kind == "registries" {
		// The action follows the item's own type: a hosted registry is
		// registered stopped over its volume (and started below); an external
		// one is a definition only.
		switch {
		case strings.HasPrefix(a.OldID, "hosted/"):
		case strings.HasPrefix(a.OldID, "external/"):
			action, ok = control.AdoptExternalRegistryAction, true
		default:
			ok = false
		}
	}
	if !ok {
		return "", fmt.Errorf("this build has no adopt command for %s yet: nothing of this kind (or after it) was adopted", a.Kind)
	}
	code, why, err := t.send.Change(action, a)
	switch {
	case err == nil && code == "", code == control.AdoptAlready:
	case code == control.AdoptExists && a.Kind == "storage" && strings.HasSuffix(a.OldID, "/default"):
		// The node's own default root exists in every new cluster; it is the
		// same place by construction, so it is left as it is.
		if t.warn != nil {
			t.warn("the default storage root " + a.OldID + " already exists in the new cluster; left as it is (check that its path is the one you want)")
		}
	case err != nil:
		return "", err
	case code == control.AdoptCheckRefused && a.Kind == "nodes":
		return "", fmt.Errorf("the cluster refused adopting the node %s: %s; if it has not joined the new cluster yet (or has not finished joining), join it under the same name and run the import again; what was adopted so far is kept", a.OldID, why)
	default:
		return "", fmt.Errorf("the new cluster refused it: %s (%s)", code, why)
	}
	if a.Kind == "registries" {
		if !strings.HasPrefix(a.OldID, "hosted/") {
			// an external registry has nothing to start
		} else if err := t.startRegistry(a); err != nil {
			return "", err
		}
	}
	got, err := t.send.Adopted(ctx, a.Kind)
	if err != nil {
		return "", err
	}
	if it, ok := got[a.OldID]; ok && it.NewID != "" {
		return it.NewID, nil
	}
	return a.OldID, nil
}

// clusterSender is the adoptSender over a logged-in session.
type clusterSender struct {
	g *globals
	c *cli.Context
	s *session
}

func (x clusterSender) Adopted(ctx context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	got, err := x.s.Client.Adopted(ctx, x.s.Target, x.s.Stored.Session, kind)
	if err != nil {
		return nil, err
	}
	out := make(map[string]exportbundle.Adopted, len(got))
	for id, a := range got {
		out[id] = exportbundle.Adopted{Digest: a.Digest, NewID: a.NewID}
	}
	return out, nil
}

func (x clusterSender) Change(action string, a exportbundle.Adoption) (string, string, error) {
	res, err := x.g.send(x.c, x.s, change{Summary: "cluster import " + a.Kind + "/" + a.OldID, Action: action, Payload: a})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

func (x clusterSender) Start(tenant, id string) (bool, error) {
	res, err := x.g.send(x.c, x.s, change{Summary: "cluster import start registry " + tenant + "/" + id, Action: "start-registry", Expected: 1, Payload: control.RegistrySelection{Tenant: tenant, ID: id}})
	if res != nil && res.Code == state.ConditionFailed {
		return false, nil
	}
	return err == nil, err
}

func (x clusterSender) Certificate(ctx context.Context, q api.AdoptCertificateQuery) (certstore.CertRecord, error) {
	r, err := x.s.Client.AdoptCertificate(ctx, x.s.Target, x.s.Stored.Session, q)
	return r.Record, err
}

func (x clusterSender) PutCertificate(request string, rec certstore.CertRecord) (string, string, error) {
	res, err := x.g.send(x.c, x.s, change{Kind: "certificate-put", Summary: "cluster import certificate " + rec.ID.String(), ID: request, Action: "create-cert-record", Payload: control.CertRecordPut{Record: rec}})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

func (x clusterSender) Credential(ctx context.Context, q api.AdoptCredentialQuery) (bool, error) {
	r, err := x.s.Client.AdoptCredential(ctx, x.s.Target, x.s.Stored.Session, q)
	return r.Already, err
}

var _ exportbundle.Target = importTarget{}

// startRegistry starts a hosted registry that was running in the old cluster.
// It is registered stopped over its adopted volume; re-registration carries
// the old operating state, so one that was stopped there stays stopped. It runs
// after every adopt, also one the cluster answers with ADOPT_ALREADY, so a run
// that stopped between the two continues here.
func (t importTarget) startRegistry(a exportbundle.Adoption) error {
	parts := strings.SplitN(strings.TrimPrefix(a.OldID, "hosted/"), "/", 2)
	if len(parts) != 2 {
		return fmt.Errorf("the registry %s has no tenant/ID", a.OldID)
	}
	var d struct{ Spec struct{ Enabled bool } }
	if err := json.Unmarshal(a.Data, &d); err != nil {
		return fmt.Errorf("the registry %s: its data is not a registry definition", a.OldID)
	}
	if !d.Spec.Enabled {
		if t.warn != nil {
			t.warn("the registry " + a.OldID + " was stopped in the old cluster; adopted stopped, not started")
		}
		return nil
	}
	started, err := t.send.Start(parts[0], parts[1])
	if err != nil {
		return fmt.Errorf("the registry %s is adopted but could not be started: %w", a.OldID, err)
	}
	if !started && t.warn != nil {
		t.warn("the registry " + a.OldID + " is past its adopted revision (started or edited since); not started again")
	}
	return nil
}

// adoptCertificate re-registers one certificate. The leader opens the sealed
// box, checks the chain and prepares the record; the record is then committed
// unchanged by create-cert-record under the same request id. A record that
// already has a created revision was committed before (this run or an earlier
// one), so it is not submitted again. The old certificate id is the chain
// fingerprint, so a rerun finds the same certificate.
func (t importTarget) adoptCertificate(ctx context.Context, a exportbundle.Adoption) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	request := hex.EncodeToString(raw[:])
	rec, err := t.send.Certificate(ctx, api.AdoptCertificateQuery{Adoption: a, Request: request})
	if err != nil {
		return "", fmt.Errorf("the certificate %s: the leader did not accept it for adoption: %w", a.OldID, err)
	}
	if rec.CreatedRevision != 0 {
		return rec.ID.String(), nil
	}
	code, why, err := t.send.PutCertificate(request, rec)
	switch {
	case err != nil:
		return "", fmt.Errorf("the certificate %s is prepared but could not be committed: %w", a.OldID, err)
	case code != "":
		return "", fmt.Errorf("the cluster refused the certificate %s: %s (%s)", a.OldID, code, why)
	}
	return rec.ID.String(), nil
}
