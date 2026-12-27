// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/sealexport"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

type fakeSealSource map[string][]byte

func (f fakeSealSource) Open(kind, oldID string) ([]byte, uint64, error) {
	v, ok := f[kind+"/"+oldID]
	if !ok {
		return nil, 0, errors.New("no such item")
	}
	return bytes.Clone(v), 7, nil
}

func (f fakeSealSource) ContentKey() ([]byte, [32]byte, error) {
	return []byte("0123456789abcdef0123456789abcdef"), [32]byte{7}, nil
}

func sealTestAAD(kind, oldID string, recipient [32]byte) []byte {
	var b []byte
	for _, f := range [][]byte{[]byte("exportseal-item"), []byte(kind), []byte(oldID), make([]byte, 32), []byte("bundle-1"), recipient[:]} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return b
}

// The seal-export call over the real loopback SFCP and Raft: an administrator
// gets boxes only the recipient key opens, in a reply that names every item;
// a narrower session, a bad request or one missing item is refused whole, and
// no refusal carries a value.
func TestSealExportActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	values := fakeSealSource{"secrets/app/db": []byte(`{"PASSWORD":"aHVudGVyMg=="}`), "certs/0a1b": []byte("PRIVATE-KEY-BYTES")}
	f.service.SealSource = func(context.Context) sealexport.Source { return values }
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	peer, session := f.peers[0], f.session
	// The cluster is not exportable until an administrator turns it on.
	public, private, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	item := func(kind, id string) api.SealExportItem {
		return api.SealExportItem{Kind: kind, OldID: id, AAD: sealTestAAD(kind, id, public)}
	}
	q := api.SealExportQuery{Recipient: public, Items: []api.SealExportItem{item("secrets", "app/db"), item("certs", "0a1b")}}
	if _, err := f.client.SealExport(f.ctx, peer, session, q); err == nil || !strings.Contains(err.Error(), ExportDisabledCode) {
		t.Fatalf("seal-export while the setting is off: %v", err)
	}
	f.change(control.ExportableAction, 0, access.ExportPolicyChange{On: true})
	reply, err := f.client.SealExport(f.ctx, peer, session, q)
	if err != nil || len(reply.Boxes) != 2 {
		t.Fatal("seal-export", err)
	}
	for _, b := range reply.Boxes {
		var want []byte
		for _, it := range q.Items {
			if it.Kind == b.Kind && it.OldID == b.OldID {
				want = values[b.Kind+"/"+b.OldID]
				got, err := exportseal.Open(private, exportbundle.WithTag(it.AAD, b.Tag), b.Box)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s/%s does not open to its value: %v", b.Kind, b.OldID, err)
				}
			}
		}
		if want == nil || b.OldRevision != 7 || bytes.Contains(b.Box, want) {
			t.Fatalf("box %s/%s: %+v", b.Kind, b.OldID, b)
		}
	}
	// Another recipient key cannot open them.
	_, other, _ := exportseal.GenerateKey()
	if _, err := exportseal.Open(other, exportbundle.WithTag(q.Items[0].AAD, reply.Boxes[0].Tag), reply.Boxes[0].Box); err == nil {
		t.Fatal("another key opened the box")
	}
	// Turning it off again stops new exports.
	f.change(control.ExportableAction, f.exportRevision(), access.ExportPolicyChange{On: false})
	if _, err := f.client.SealExport(f.ctx, peer, session, q); err == nil || !strings.Contains(err.Error(), ExportDisabledCode) {
		t.Fatalf("seal-export after turning it off: %v", err)
	}
	f.change(control.ExportableAction, f.exportRevision(), access.ExportPolicyChange{On: true})
	// A narrower session is refused.
	narrow := session
	narrow.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	narrow.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(narrow))
	if _, err := f.client.SealExport(f.ctx, peer, narrow, q); err == nil {
		t.Fatal("seal-export beyond scope")
	}
	// One missing item refuses the whole request, and the error holds no value.
	missing := api.SealExportQuery{Recipient: public, Items: []api.SealExportItem{item("secrets", "app/db"), item("secrets", "app/gone")}}
	if _, err := f.client.SealExport(f.ctx, peer, session, missing); err == nil || strings.Contains(err.Error(), "PRIVATE-KEY-BYTES") || strings.Contains(err.Error(), "aHVudGVyMg") {
		t.Fatal("a missing item was not refused whole", err)
	}
	// An AAD for another recipient refuses the request before any value is read.
	bad := api.SealExportQuery{Recipient: public, Items: []api.SealExportItem{{Kind: "secrets", OldID: "app/db", AAD: sealTestAAD("secrets", "app/db", other.Public())}}}
	if _, err := f.client.SealExport(f.ctx, peer, session, bad); err == nil {
		t.Fatal("an AAD for another recipient was accepted")
	}
}

// The log line counts every kind under its own name.
func TestSealExportLogCountsEachKind(t *testing.T) {
	q := sealexport.Request{Items: []sealexport.Item{
		{Kind: sealexport.KindSecret}, {Kind: sealexport.KindSecret}, {Kind: sealexport.KindCert},
		{Kind: sealexport.KindCredential}, {Kind: sealexport.KindCredential}, {Kind: sealexport.KindCredential},
	}}
	if got := kinds(q); got != "secrets=2 certs=1 user-credentials=3" {
		t.Fatal(got)
	}
}

// exportRevision is the committed revision of the exportable setting.
func (f *volumeFileWireFixture) exportRevision() uint64 {
	f.t.Helper()
	c, err := f.policy.Catalog(f.read().State)
	if err != nil {
		f.t.Fatal(err)
	}
	return c.Export().Revision
}
