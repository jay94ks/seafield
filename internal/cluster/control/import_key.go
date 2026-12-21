// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// ImportKeyKey holds whether the cluster is open to an import and which key
// epoch it is. The receiving key itself is in no book and on no disk: every
// voter derives it from the cluster master and the epoch (exportseal.DeriveKey),
// and a revoked or never opened cluster derives nothing.
const ImportKeyKey = "control/import-key"

const (
	// OpenImportKeyAction opens the cluster to an import: a new epoch, so a
	// key shown earlier never comes back. Change.Expected is the book's
	// revision it was read at.
	OpenImportKeyAction = "open-import-key"
	// RevokeImportKeyAction closes it; the epoch's key is no longer
	// derived anywhere.
	RevokeImportKeyAction = "revoke-import-key"
)

// Import key refusal codes.
const (
	// ImportKeyChanged: another change got in first (the revision moved).
	ImportKeyChanged = "IMPORT_KEY_CHANGED"
	// ImportKeyNotOpen: revoke of a closed import.
	ImportKeyNotOpen = "IMPORT_KEY_NOT_OPEN"
)

// ImportKeyChange carries nothing: the action says what happens and
// Change.Expected the revision it applies to.
type ImportKeyChange struct{}

// ImportKey is the committed state: Epoch counts the openings, Open says
// whether the current epoch's key may be derived. Who opened or revoked it and
// when is not state: the event log has it (import-key-opened and
// import-key-revoked).
type ImportKey struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Epoch    uint64
	Open     bool
}

// ImportKey reads the book; a cluster that never opened one is closed at
// epoch 0.
func (p Policy) ImportKey(s state.State) (ImportKey, error) {
	out := ImportKey{Schema: 1, Cluster: p.Cluster}
	raw, revision, err := readCheckpoint(s, ImportKeyKey, p.Cluster, p.TrustRoot)
	if err != nil || raw == nil {
		return out, err
	}
	if canonical(raw, &out) != nil || out.Schema != 1 || out.Cluster != p.Cluster || out.Revision != revision || out.Epoch == 0 || out.Revision < out.Epoch {
		return out, ErrCatalog
	}
	return out, nil
}

func (p Policy) reduceImportKey(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	p, err := p.Current(s)
	if err != nil || cmd.Kind != state.Module || cmd.Key != ImportKeyKey {
		return nil, state.Forbidden
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(c, cmd, false)
	if err != nil || (op.Change.Action != OpenImportKeyAction && op.Change.Action != RevokeImportKeyAction) || c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "") != nil {
		return nil, state.Forbidden
	}
	var q ImportKeyChange
	if canonical(op.Change.Payload, &q) != nil {
		return nil, state.Invalid
	}
	k, err := p.ImportKey(s)
	if err != nil || k.Revision == ^uint64(0) {
		return nil, state.Invalid
	}
	if op.Change.Expected != k.Revision {
		w, code := state.RefuseCode(ImportKeyChanged, "import key: the book moved since it was read")
		return w, code
	}
	switch op.Change.Action {
	case OpenImportKeyAction:
		k.Epoch++
		k.Open = true
	default:
		if !k.Open {
			w, code := state.RefuseCode(ImportKeyNotOpen, "import key: the cluster is not open to an import")
			return w, code
		}
		k.Open = false
	}
	k.Revision++
	raw, err := json.Marshal(k)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, ImportKeyKey, p.Cluster, p.TrustRoot, k.Revision, raw)
}

// importKeyEvents records who opened or revoked the import and why: the
// signed operation of the applied command, so the book holds no actor or time.
func importKeyEvents(_ Policy, e EventInput, emit eventEmitter) error {
	if e.Origin == nil || !e.rootChanged() {
		return nil
	}
	kind := "import-key-opened"
	if e.Action == RevokeImportKeyAction {
		kind = "import-key-revoked"
	}
	detail := e.Base
	detail.Operation = e.Origin.RequestID
	eventReason(&detail, *e.Origin)
	emit(kind, "cluster", eventlog.Target{}, detail)
	return nil
}

var importKeyBook = Book{
	Key:       ImportKeyKey,
	Actions:   []string{OpenImportKeyAction, RevokeImportKeyAction},
	Reduce:    Policy.reduceImportKey,
	Authorize: authorizeCluster,
	Events:    importKeyEvents,
}
