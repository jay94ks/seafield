// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// builtinLedger is the builtin credential store of this node: sealed
// records in Raft (control/credentials); each is opened with a data key that
// only current voters hold in boxes sealed to their own node keys.
type builtinLedger struct{ r *Runtime }

func (l builtinLedger) Cluster() [32]byte { return l.r.controlPolicy.Cluster }
func (l builtinLedger) Self() [32]byte    { return l.r.commandIdentity().Public }

// Ready reads only local applied state: the voter that seals or opens a
// record checks the current quorum view again on every read and write.
func (l builtinLedger) Ready() bool {
	r := l.r
	if r.historicalOwner || r.reports == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second)
	defer cancel()
	_, members, err := r.members(ctx, false)
	if err != nil || !members.VoterKey(l.Self()) {
		return false
	}
	return true
}

func (l builtinLedger) HandOver(ctx context.Context, rec credentials.BuiltinRecord, key []byte) error {
	if !rec.ValidPayload() {
		return credentials.ErrDenied
	}
	return l.r.handOverDataKey(ctx, credentialKeyItem(rec.ID), key, rec.Sealed, nil)
}

func (l builtinLedger) Payload(ctx context.Context, rec credentials.BuiltinRecord) ([]byte, error) {
	return l.r.dataPayload(ctx, credentialKeyItem(rec.ID), rec.Digest)
}

func (l builtinLedger) OpenKey(ctx context.Context, rec credentials.BuiltinRecord) ([]byte, error) {
	return l.r.openDataKey(ctx, credentialKeyItem(rec.ID), rec.KeyID)
}

// Lost reports whether a force removal accepted losing rec: the committed state
// marks its digest.
func (l builtinLedger) Lost(ctx context.Context, rec credentials.BuiltinRecord) bool {
	view, err := l.r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local || !l.r.controlPolicy.LostSecret(view.State, control.HolderCredential, rec.ID, rec.Digest) {
		return false
	}
	// The caller answers as for a wrong password; the reason is only here.
	logsub.Changed(logsub.Engine, "credential-lost/"+rec.ID, "credential record %s was lost when a node was removed; set the credential again (sfcli node lost lists the lost secrets)", rec.ID)
	return true
}

func (l builtinLedger) Record(ctx context.Context, id string) (credentials.BuiltinRecord, bool, error) {
	view, err := l.r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return credentials.BuiltinRecord{}, false, sfcp.ErrAdmission
	}
	members, err := l.r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(l.Self()) {
		return credentials.BuiltinRecord{}, false, credentials.ErrBuiltinUnavailable
	}
	return l.r.controlPolicy.BuiltinCredential(view.State, id)
}

// submit sends one signed store report. A ConditionFailed answer is a
// committed refusal (the store root moved or the record changed), so the
// caller may re-read and decide again; any other failure is unknown.
func (l builtinLedger) submit(ctx context.Context, action string, record *credentials.BuiltinRecord, id string) (state.Code, error) {
	view, err := l.r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return 0, sfcp.ErrAdmission
	}
	self := l.r.commandIdentity()
	report := control.CredentialStoreReport{Schema: 1, Cluster: l.Cluster(), Reporter: self.Public, RootRevision: view.State.Object(control.CredentialsKey).Revision, Epoch: view.State.ModuleEpoch(), At: uint64(time.Now().Unix()), Action: action, Record: record, ID: id}
	report.Signature = ed25519.Sign(self.Private, control.CredentialStoreBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return 0, err
	}
	reply, err := l.r.appCall(ctx, "credential-store-report", raw)
	if err != nil {
		return 0, err
	}
	if reply.Committed == nil {
		return 0, sfcp.ErrAdmission
	}
	return reply.Committed.Result.Code, nil
}

func (l builtinLedger) Put(ctx context.Context, record credentials.BuiltinRecord) error {
	return putRecord(record,
		func() (credentials.BuiltinRecord, bool, error) { return l.Record(ctx, record.ID) },
		func() (state.Code, error) { return l.submit(ctx, "put", &record, "") },
		func() { l.r.dataHandOverRefused(credentialKeyItem(record.ID), record.Digest) })
}

// putRecord writes a record once. end runs only for a definite end of the
// hand-over: the cluster refused the record (or holds a different one) and no
// attempt of this call has an unknown outcome. A submit that failed without a
// committed result may still commit, so after one nothing is ever discarded,
// whatever the earlier attempts said; a failed read ends nothing.
func putRecord(record credentials.BuiltinRecord, read func() (credentials.BuiltinRecord, bool, error), submit func() (state.Code, error), end func()) error {
	unknown := false
	finish := func(err error) error {
		if !unknown {
			end()
		}
		return err
	}
	for range 3 {
		old, found, err := read()
		if err != nil {
			return err
		}
		if found {
			// Only this call's own earlier attempt can have written the same
			// sealed bytes; anything else is a different original write.
			if credentials.SameBuiltin(old, record) {
				return nil
			}
			return finish(credentials.ErrDenied)
		}
		code, err := submit()
		if err != nil {
			unknown = true
			return err
		}
		if code == state.Applied {
			return nil
		}
		if code != state.ConditionFailed {
			return finish(credentials.ErrDenied)
		}
	}
	return finish(credentials.ErrDenied)
}

func (l builtinLedger) Consume(ctx context.Context, id string) error {
	for range 3 {
		old, found, err := l.Record(ctx, id)
		if err != nil {
			return err
		}
		if !found || old.Consumed {
			return credentials.ErrDenied
		}
		code, err := l.submit(ctx, "consume", nil, id)
		if err != nil {
			return err
		}
		if code == state.Applied {
			return nil
		}
		if code != state.ConditionFailed {
			return credentials.ErrDenied
		}
	}
	return credentials.ErrDenied
}
