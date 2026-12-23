// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth"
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
	// AdoptApp sends adopt-app with its upload. A refusal comes back as its
	// code and reason, like Change.
	AdoptApp(a exportbundle.Adoption) (reasonCode, reason string, err error)
	// Credential stores one sealed verifier. already says it was there.
	Credential(ctx context.Context, q api.AdoptCredentialQuery) (already bool, err error)
	// Check asks the node that holds an old volume for its signed check.
	Check(ctx context.Context, q api.AdoptCheckQuery) (adopt.Check, error)
	// Volume sends adopt-volume with the owner node's check. A refusal comes
	// back as its code and reason, like Change.
	Volume(a exportbundle.Adoption, ck adopt.Check, stopped *adopt.Check) (reasonCode, reason string, err error)
	// SecretValue gives an adopted builtin secret its value: the sealed box goes
	// through the ordinary value write, never opened here.
	SecretValue(a exportbundle.Adoption, realm, object string, keys []string) error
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
	"tenants":  control.AdoptTenantAction,
	"storage":  control.AdoptStorageAction,
	"networks": control.AdoptNetworkAction,
	"domains":  control.AdoptDomainAction,
	"users":    control.AdoptUserAction,
	"group":    control.AdoptGroupAction,
	"nodes":    control.AdoptNodeAction,
	"volumes":  control.AdoptVolumeAction,
	"secrets":  control.AdoptSecretAction,
	// registries: the hosted action; an external one switches in Adopt.
	"registries": control.AdoptRegistryAction,
	"apps":       control.AdoptAppAction,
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
	old  oldCluster
}

// oldCluster says where the old cluster's daemon keeps its state on the nodes:
// the importer knows it (the operator may have moved it aside), an exported
// item does not. The zero value is the defaults of a package install.
type oldCluster struct {
	Root    string            // the state root on every node, "" for /var/lib/sfc
	Roots   map[string]string // per node, over Root
	Sockets []string          // the local sockets of the old daemon, none for /run/sfc/mgmt.sock
}

func (o oldCluster) root(node string) string {
	if r := o.Roots[node]; r != "" {
		return r
	}
	if o.Root != "" {
		return o.Root
	}
	return "/var/lib/sfc"
}

func (o oldCluster) sockets() []string {
	if len(o.Sockets) > 0 {
		return o.Sockets
	}
	return []string{"/run/sfc/mgmt.sock"}
}

// stopAnswer is one node's answer to "is the old cluster stopped here".
type stopAnswer struct {
	Node, Root string
	OK         bool
	Reason     string
}

// StopQuestions asks, for a dry run, every node that holds a volume the import
// would adopt whether the old cluster is stopped on it. It is the same
// read-only question the real import asks before each adopt-volume (nothing is
// written, nothing is kept). A node that cannot be asked, an absent state root
// and a running old sfcd are all answers that say "not stopped": silence is
// never read as stopped.
func (t importTarget) StopQuestions(ctx context.Context, b exportbundle.Bundle, steps []exportbundle.Step) ([]stopAnswer, error) {
	m, err := b.Manifest()
	if err != nil {
		return nil, err
	}
	digests := map[string]string{}
	for _, e := range m.Entries {
		if e.Kind == "volumes" {
			digests[e.OldID] = e.Digest
		}
	}
	data := map[string][]byte{}
	for _, it := range b.Items {
		if it.Kind == "volumes" {
			data[it.OldID] = it.Data
		}
	}
	first := map[string][32]byte{} // node -> digest of its first volume, which binds the question
	for _, s := range steps {
		if s.Kind != "volumes" || s.Action != "adopt" {
			continue
		}
		var d control.VolumeAdoptionData
		if err := json.Unmarshal(data[s.OldID], &d); err != nil || d.Node == "" {
			return nil, fmt.Errorf("the volume %s: its data does not name the node", s.OldID)
		}
		if _, ok := first[d.Node]; ok {
			continue
		}
		raw, err := hex.DecodeString(digests[s.OldID])
		var digest [32]byte
		if err != nil || len(raw) != len(digest) {
			return nil, fmt.Errorf("the volume %s: its export digest is not 32 bytes of hex", s.OldID)
		}
		copy(digest[:], raw)
		first[d.Node] = digest
	}
	nodes := make([]string, 0, len(first))
	for n := range first {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	out := make([]stopAnswer, 0, len(nodes))
	for _, n := range nodes {
		root := t.old.root(n)
		a := stopAnswer{Node: n, Root: root}
		sc, err := t.send.Check(ctx, api.AdoptCheckQuery{Node: n, ExportDigest: first[n], OldRoot: root, OldSockets: t.old.sockets()})
		switch {
		case err != nil:
			a.Reason = "the node could not be asked: " + err.Error()
		case sc.Verdict != adopt.VerdictOK:
			a.Reason = sc.Reason
		default:
			a.OK = true
		}
		out = append(out, a)
	}
	return out, nil
}

func (t importTarget) selected(kind string) bool {
	return len(t.only) == 0 || slices.Contains(t.only, kind)
}

func (t importTarget) Adopted(ctx context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	if !t.selected(kind) || kind == "user-credentials" || kind == "secrets" {
		// The new cluster keeps no per-credential adopted record to read; a
		// repeat answers Already. A secret is adopted in two steps (the object,
		// then its value write); the adopted list cannot say whether the second
		// finished, so every run adopts it again (ADOPT_ALREADY) and continues
		// the same value write, which is fixed by the export item.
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
	var code, why string
	var err error
	switch a.Kind {
	case "volumes":
		code, why, err = t.adoptVolume(ctx, a)
	case "apps":
		code, why, err = t.send.AdoptApp(a)
	default:
		code, why, err = t.send.Change(action, a)
	}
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
	if a.Kind == "secrets" {
		if err := t.secretValue(a); err != nil {
			return "", err
		}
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
	res, err := x.g.send(x.c, x.s, change{ID: adoptRequestID(a), Summary: "cluster import " + a.Kind + "/" + a.OldID, Action: action, Payload: a})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

func (x clusterSender) Start(tenant, id string) (bool, error) {
	res, err := x.g.send(x.c, x.s, change{ID: startRequestID(tenant, id), Summary: "cluster import start registry " + tenant + "/" + id, Action: "start-registry", Expected: 1, Payload: control.RegistrySelection{Tenant: tenant, ID: id}})
	if res != nil && res.Code == state.ConditionFailed {
		return false, nil
	}
	return err == nil, err
}

func (x clusterSender) Check(ctx context.Context, q api.AdoptCheckQuery) (adopt.Check, error) {
	r, err := x.s.Client.AdoptCheck(ctx, x.s.Target, x.s.Stored.Session, q)
	return r.Check, err
}

func (x clusterSender) Volume(a exportbundle.Adoption, ck adopt.Check, stopped *adopt.Check) (string, string, error) {
	res, err := x.g.send(x.c, x.s, change{ID: adoptRequestID(a), Summary: "cluster import volumes/" + a.OldID, Action: control.AdoptVolumeAction, Payload: control.VolumeAdopt{Adoption: a, Check: ck, Stopped: stopped}})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

func (x clusterSender) SecretValue(a exportbundle.Adoption, realm, object string, keys []string) error {
	return x.g.adoptSecretWrite(x.c, x.s, realm, object, secretWriteID(a), keys, &userauth.SecretAdopt{Kind: a.Kind, OldID: a.OldID, BundleID: a.BundleID, Data: a.Data, Sealed: a.Sealed})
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

// adoptVolume re-registers a volume: the node that holds it is asked for a
// signed check first (the engine volume under its old name, or the fixed
// directory under its storage root), and adopt-volume carries that check as its
// evidence. Nothing is created or relabelled. A server's cluster image store is
// not adopted: its node makes its own.
func (t importTarget) adoptVolume(ctx context.Context, a exportbundle.Adoption) (string, string, error) {
	var d control.VolumeAdoptionData
	err := json.Unmarshal(a.Data, &d)
	if err == nil && d.Images != "" && d.Tenant == "" && d.App == "" {
		if t.warn != nil {
			t.warn("the cluster image store " + a.OldID + " is not adopted; its server makes a new one (images stay in their registries)")
		}
		return "", "", nil
	}
	switch {
	case err != nil || d.Node == "":
		return "", "", fmt.Errorf("the volume %s: its data does not name the node", a.OldID)
	case d.Fixed && (d.FixedRoot == "" || d.FixedPath == ""):
		return "", "", fmt.Errorf("the volume %s: its data does not name the storage root and path", a.OldID)
	case !d.Fixed && (d.Native == "" || d.Owner == ""):
		return "", "", fmt.Errorf("the volume %s: its data does not name the node, engine volume and owner", a.OldID)
	}
	raw, err := hex.DecodeString(a.Digest)
	var digest [32]byte
	if err != nil || len(raw) != len(digest) {
		return "", "", fmt.Errorf("the volume %s: its export digest is not 32 bytes of hex", a.OldID)
	}
	copy(digest[:], raw)
	q := api.AdoptCheckQuery{Node: d.Node, Native: d.Native, Owner: d.Owner, ExportDigest: digest}
	if d.Fixed {
		q = api.AdoptCheckQuery{Node: d.Node, FixedRoot: d.FixedRoot, FixedPath: d.FixedPath, ExportDigest: digest}
	}
	ck, err := t.send.Check(ctx, q)
	if err != nil {
		return "", "", fmt.Errorf("the volume %s: the node %s could not be asked for its check (is it a member of the new cluster and reachable?): %w", a.OldID, d.Node, err)
	}
	// The node also proves that the old cluster is stopped on it: two clusters
	// never write one disk. Anything but a stopped old cluster stops the import
	// here, with the node's own word for it, so a missing or unreadable state
	// root is never read as "stopped".
	root := t.old.root(d.Node)
	sc, err := t.send.Check(ctx, api.AdoptCheckQuery{Node: d.Node, ExportDigest: digest, OldRoot: root, OldSockets: t.old.sockets()})
	if err != nil {
		return "", "", fmt.Errorf("the volume %s: the node %s could not be asked whether the old cluster is stopped: %w", a.OldID, d.Node, err)
	}
	if sc.Verdict != adopt.VerdictOK {
		return "", "", fmt.Errorf("the volume %s: the old cluster is not confirmed stopped on node %s at %s (%s); stop it (or name its state root), then run the import again", a.OldID, d.Node, root, sc.Reason)
	}
	return t.send.Volume(a, ck, &sc)
}

// adoptRequestID is the operation ID of one attempt to adopt an item. Each
// attempt has its own: a saved refusal must not answer a later run (the cluster
// may have what was missing by then), and the cluster's record of the adoption
// is what makes a repeat harmless (ADOPT_ALREADY).
func adoptRequestID(a exportbundle.Adoption) string {
	var raw [4]byte
	_, _ = rand.Read(raw[:])
	return "adopt-" + a.Digest[:min(40, len(a.Digest))] + "-" + hex.EncodeToString(raw[:])
}

// startRequestID is the operation ID of the start of an adopted registry.
func startRequestID(tenant, id string) string {
	h := sha256.Sum256([]byte("start-registry\x00" + tenant + "\x00" + id))
	return "adopt-start-" + hex.EncodeToString(h[:16])
}

// secretWriteID is the value write of an adopted secret. It is fixed by the
// export item, so running the import again continues the same write.
func secretWriteID(a exportbundle.Adoption) string {
	return "adopt-" + a.Digest[:min(32, len(a.Digest))]
}

// secretValue gives an adopted builtin secret its value. A secret that an
// external provider holds (it has a reference) carries no sealed box and has
// nothing to write.
func (t importTarget) secretValue(a exportbundle.Adoption) error {
	var d control.VaultAdoption
	if err := json.Unmarshal(a.Data, &d); err != nil {
		return fmt.Errorf("the secret %s: its data is not a secret definition", a.OldID)
	}
	if d.Reference != nil || len(a.Sealed) == 0 {
		return nil
	}
	if err := t.send.SecretValue(a, d.Realm, d.ID, d.Keys); err != nil {
		return fmt.Errorf("the secret %s is adopted but its value could not be written (run the import again to continue the same write): %w", a.OldID, err)
	}
	return nil
}
