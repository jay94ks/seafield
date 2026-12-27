// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/secrets"
)

// BuiltinProfile is the credential provider every cluster has. Its records
// live in replicated Raft state, sealed with a random data key per record
// that only the voters hold, each in a box sealed to its own node key
// (internal/nodeseal). An installed external provider cannot use this name.
const BuiltinProfile = "builtin"

// BuiltinInfo separates credential keys from the other keys of the cluster.
const BuiltinInfo = "sfc/credential/v1"

// MaxBuiltinSealed bounds one sealed record (nonce, material, tag).
const MaxBuiltinSealed = MaxMaterial + secrets.SealOverhead

// ErrBuiltinUnavailable means this node cannot open builtin records: it is
// not a current voter.
var ErrBuiltinUnavailable = errors.New("builtin credential store needs a voter")

// BuiltinRecord is one builtin credential as stored in Raft. It is public
// binding data plus Digest, the sha256 of the sealed payload. Sealed is
// AES-256-GCM over the protected material; it is never serialized, so no Raft
// log, snapshot or non-voter replica holds it: the voters keep it in their own
// stores next to the box of its data key. Consumed is set once by a
// single-use login.
type BuiltinRecord struct {
	Schema     uint8
	Cluster    [32]byte
	ID         string
	Reference  string
	Receipt    string
	User       string
	Credential string
	Method     access.Method
	At         int64
	Sealer     [32]byte
	// KeyID is the sha256 of the record's data key, which no Raft record holds.
	KeyID  [32]byte
	Digest [32]byte
	// Sealed is carried in memory by the writer and by a reader that loaded it.
	Sealed   []byte `json:"-"`
	Consumed bool   `json:",omitempty"`
}

// BuiltinID names the record of a verifier reference.
func BuiltinID(reference string) string {
	digest := sha256.Sum256([]byte("sfc-builtin-credential-id-1\x00" + reference))
	return hex.EncodeToString(digest[:])
}

func validHex32(s string) bool {
	raw, err := hex.DecodeString(s)
	return err == nil && len(raw) == 32 && hex.EncodeToString(raw) == s
}

// Valid checks the public shape. It cannot check the sealed contents.
func (r BuiltinRecord) Valid(cluster [32]byte) bool {
	ref, err := Reference(r.Reference)
	return err == nil && r.Schema == 1 && r.Cluster == cluster && cluster != ([32]byte{}) && ref.Profile == BuiltinProfile && strings.HasPrefix(ref.Object, "system/credentials/") && ref.Revision == 1 &&
		r.ID == BuiltinID(r.Reference) && validHex32(r.Receipt) && identifier(r.User) && identifier(r.Credential) &&
		(r.Method == access.Password || r.Method == access.Token || r.Method == access.RecoveryCard) && r.At > 0 && r.At <= 1<<62 && r.Sealer != ([32]byte{}) && r.KeyID != ([32]byte{}) && r.Digest != ([32]byte{})
}

// ValidPayload checks that Sealed is the payload Digest names.
func (r BuiltinRecord) ValidPayload() bool {
	return len(r.Sealed) > secrets.SealOverhead && len(r.Sealed) <= MaxBuiltinSealed && sha256.Sum256(r.Sealed) == r.Digest
}

func builtinAAD(r BuiltinRecord) []byte {
	r.Sealed, r.Digest, r.Consumed = nil, [32]byte{}, false
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-builtin-credential-1\x00"), raw...)
}

func builtinSalt(id string) ([]byte, error) {
	if !validHex32(id) {
		return nil, ErrDenied
	}
	return hex.DecodeString(id)
}

// SealBuiltin encrypts material for record r (Sealed is replaced).
func SealBuiltin(key []byte, r BuiltinRecord, material []byte) (BuiltinRecord, error) {
	if len(key) != 32 || len(material) == 0 || len(material) > MaxMaterial {
		return BuiltinRecord{}, ErrDenied
	}
	salt, err := builtinSalt(r.ID)
	if err != nil {
		return BuiltinRecord{}, err
	}
	r.Consumed = false
	r.KeyID = sha256.Sum256(key)
	if r.Sealed, err = secrets.SealRecord(key, salt, BuiltinInfo, material, builtinAAD(r)); err != nil {
		return BuiltinRecord{}, ErrDenied
	}
	r.Digest = sha256.Sum256(r.Sealed)
	if !r.Valid(r.Cluster) || !r.ValidPayload() {
		return BuiltinRecord{}, ErrDenied
	}
	return r, nil
}

// OpenBuiltin returns the protected material of r. The caller clears it.
func OpenBuiltin(key []byte, r BuiltinRecord) ([]byte, error) {
	if len(key) != 32 || sha256.Sum256(key) != r.KeyID || !r.Valid(r.Cluster) || !r.ValidPayload() {
		return nil, ErrDenied
	}
	salt, err := builtinSalt(r.ID)
	if err != nil {
		return nil, err
	}
	out, err := secrets.OpenRecord(key, salt, BuiltinInfo, r.Sealed, builtinAAD(r))
	if err != nil {
		return nil, ErrDenied
	}
	return out, nil
}

// BuiltinLedger is the node's view of the replicated builtin records.
// Record reads the current quorum-backed state. Put and Consume are single
// Raft writes: Put succeeds only for an absent ID, Consume only once per
// record; any other answer leaves the effect unknown.
type BuiltinLedger interface {
	Cluster() [32]byte
	Self() [32]byte
	// Ready reports whether this node is a current voter.
	Ready() bool
	// HandOver gives the data key of record r and its sealed payload to the
	// voters, the key sealed to each voter's own node key, before the record
	// is written.
	HandOver(ctx context.Context, r BuiltinRecord, key []byte) error
	// Payload is the sealed payload that r.Digest names: this node's own copy,
	// or a voter's.
	Payload(ctx context.Context, r BuiltinRecord) ([]byte, error)
	// OpenKey is the data key of r: this node's own box, or a holder's.
	OpenKey(ctx context.Context, r BuiltinRecord) ([]byte, error)
	// Lost reports whether a force removal accepted losing r (no live node held
	// it). A reader asks only after opening it failed.
	Lost(ctx context.Context, r BuiltinRecord) bool
	Record(ctx context.Context, id string) (BuiltinRecord, bool, error)
	Put(ctx context.Context, r BuiltinRecord) error
	Consume(ctx context.Context, id string) error
}

// ErrLost: the value was lost when a node was removed. To a caller it is the
// plain denial, word for word, so a login for an account whose verifier was lost
// answers exactly as a wrong password does; only errors.Is(err, ErrLost) tells
// the node's own log and its administrator apart.
var ErrLost error = lostDenial{}

type lostDenial struct{}

func (lostDenial) Error() string        { return ErrDenied.Error() }
func (lostDenial) Unwrap() error        { return ErrDenied }
func (lostDenial) Is(target error) bool { _, ok := target.(lostDenial); return ok }

type builtinStore struct{ ledger BuiltinLedger }

// NewBuiltinStore wraps the node's ledger as the builtin provider.
func NewBuiltinStore(ledger BuiltinLedger) Store {
	return builtinStore{ledger}
}

func (s builtinStore) Ready() bool { return s.ledger != nil && s.ledger.Ready() }

func (s builtinStore) Put(ctx context.Context, ref secrets.Reference, receipt string, material []byte, binding Binding) error {
	if !s.Ready() {
		return ErrBuiltinUnavailable
	}
	reference := binding.Reference
	r := BuiltinRecord{Schema: 1, Cluster: s.ledger.Cluster(), ID: BuiltinID(reference), Reference: reference, Receipt: receipt, User: binding.User, Credential: binding.Credential, Method: binding.Method, At: binding.At, Sealer: s.ledger.Self()}
	if ref.Profile != BuiltinProfile || reference != "vault/"+ref.Profile+"/"+ref.Object+"@1" {
		return ErrDenied
	}
	// A record that exists keeps its data key: nothing is handed over for it.
	if _, found, err := s.ledger.Record(ctx, r.ID); err != nil || found {
		return ErrDenied
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return ErrDenied
	}
	defer clear(key)
	sealed, err := SealBuiltin(key, r, material)
	if err != nil {
		return err
	}
	if err = s.ledger.HandOver(ctx, sealed, key); err != nil {
		return err
	}
	return s.ledger.Put(ctx, sealed)
}

func (s builtinStore) read(ctx context.Context, ref secrets.Reference, receipt string) ([]byte, error) {
	if !s.Ready() {
		return nil, ErrBuiltinUnavailable
	}
	reference := "vault/" + ref.Profile + "/" + ref.Object + "@1"
	r, found, err := s.ledger.Record(ctx, BuiltinID(reference))
	if err != nil || !found || r.Reference != reference || receipt != "" && r.Receipt != receipt {
		return nil, ErrDenied
	}
	key, err := s.ledger.OpenKey(ctx, r)
	if err != nil {
		return nil, s.unreadable(ctx, r)
	}
	defer clear(key)
	if r.Sealed, err = s.ledger.Payload(ctx, r); err != nil {
		return nil, s.unreadable(ctx, r)
	}
	return OpenBuiltin(key, r)
}

// unreadable is the answer when r could not be opened: ErrLost when a removal
// accepted losing it, else the plain denial.
func (s builtinStore) unreadable(ctx context.Context, r BuiltinRecord) error {
	if s.ledger.Lost(ctx, r) {
		return ErrLost
	}
	return ErrDenied
}

func (s builtinStore) Read(ctx context.Context, ref secrets.Reference, receipt string) ([]byte, error) {
	if receipt == "" {
		return nil, ErrDenied
	}
	return s.read(ctx, ref, receipt)
}

func (s builtinStore) Fetch(ctx context.Context, ref secrets.Reference) ([]byte, error) {
	return s.read(ctx, ref, "")
}

func (s builtinStore) Consume(ctx context.Context, ref secrets.Reference) error {
	if !s.Ready() {
		return ErrBuiltinUnavailable
	}
	return s.ledger.Consume(ctx, BuiltinID("vault/"+ref.Profile+"/"+ref.Object+"@1"))
}

func (builtinStore) Close() {}

// SameBuiltin reports whether two records are the same original write.
func SameBuiltin(a, b BuiltinRecord) bool {
	a.Consumed, b.Consumed = false, false
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
