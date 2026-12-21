// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// ACMEResponderKey is the book of the HTTP-01 responder address (0.2): the
// one setting that used to live in the certificate catalog.
const ACMEResponderKey = "control/acme-responder"

// ACMEResponder reads the book; an empty one when nothing was written yet.
func (p Policy) ACMEResponder(s state.State) (certstore.ACMEResponderBook, error) {
	b := certstore.NewACMEResponderBook(p.Cluster)
	raw, revision, err := readCheckpoint(s, ACMEResponderKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return b, err
	}
	if raw == nil {
		return b, nil
	}
	if canonical(raw, &b) != nil || b.Cluster != p.Cluster || b.Revision != revision || b.Validate() != nil {
		return b, ErrCatalog
	}
	return b, nil
}

func (p Policy) reduceACMEResponder(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != ACMEResponderKey || cmd.Kind != state.Module {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeCertificate(users, op) != nil {
		return nil, state.Forbidden
	}
	b, err := p.ACMEResponder(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Action != "set-acme-responder" {
		return nil, state.Invalid
	}
	var q ACMEResponderChange
	if canonical(op.Change.Payload, &q) != nil {
		return nil, state.Invalid
	}
	if n, ok := certstore.NormalizeResponder(q.Address); q.Address != "" && (!ok || n != q.Address) {
		return nil, state.Invalid
	}
	if b, err = b.Set(q.Address, op.Session.User, op.Change.Expected, op.At); err != nil {
		return nil, state.ConditionFailed
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, ACMEResponderKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// acmeResponderBook is the ACMEResponderKey book (books.go).
var acmeResponderBook = Book{
	Key:       ACMEResponderKey,
	Actions:   []string{"set-acme-responder"},
	Authorize: catalogScope(Policy.authorizeCertificate),
	Reduce:    Policy.reduceACMEResponder,
}
