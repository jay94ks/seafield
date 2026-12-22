// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vpnd"
	vpnanswer "github.com/jay94ks/seafield/internal/vpnd/answer"
)

func vpnKeyRuntime(t *testing.T) (*Runtime, *vpnanswer.ServerKey, func(api.VPNKeyQuery) api.VPNKeyReply) {
	t.Helper()
	id, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: [32]byte{4}}}
	ring := &vpnanswer.ServerKey{}
	r.vpnKeyring = ring
	r.vpnKeyringOnce.Do(func() {})
	return r, ring, func(q api.VPNKeyQuery) api.VPNKeyReply {
		t.Helper()
		out, err := r.requestVPNKey(context.Background(), q, id.Public)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return out
	}
}

func keyOf(b byte) (id, key string) {
	var p [32]byte
	p[0] = b
	return vpnd.KeyIDOf(p), base64.StdEncoding.EncodeToString(p[:])
}

// One node's side of a command: it needs an sfvd that asked lately, a second
// start is refused while one is open, status follows it to done only when sfvd
// reports, a command this node never had is unknown, and an open one that
// sfvd has not taken can be taken back.
func TestVPNKeyCommandOnTheNodeItself(t *testing.T) {
	_, ring, ask := vpnKeyRuntime(t)
	if st := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyRecreate}); st.State != "refused" || st.Reason == "" || st.Online {
		t.Fatalf("without an sfvd that asked: %+v", st)
	}
	before, bkey := keyOf(1)
	if err := ring.Report(vpnd.Request{KeyID: before, Key: bkey, SFVD: "0.2.0", Protocols: []string{"wireguard"}}); err != nil {
		t.Fatal(err)
	}
	if shown := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyShow}); !shown.Online || !shown.Reported || shown.Current != before || shown.PublicKey != bkey || shown.SFVD != "0.2.0" || len(shown.Protocols) != 1 {
		t.Fatalf("show = %+v", shown)
	}
	start := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyRecreate})
	if len(start.Request) != 16 || start.State != vpnanswer.CmdOpen || start.Before != before || start.Command != api.VPNKeyRecreate {
		t.Fatalf("start = %+v", start)
	}
	if busy := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyDestroy}); busy.State != "refused" || busy.Reason == "" {
		t.Fatalf("a second start while one is open: %+v", busy)
	}
	if st := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStatus, Request: start.Request}); st.State != vpnanswer.CmdOpen {
		t.Fatalf("status = %+v", st)
	}
	// What sfvd does: it makes the key, uses it, and reports with the command id.
	after, akey := keyOf(2)
	if err := ring.Report(vpnd.Request{Request: start.Request, KeyID: after, Key: akey, SFVD: "0.2.0", Protocols: []string{"wireguard"}}); err != nil {
		t.Fatal(err)
	}
	if st := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStatus, Request: start.Request}); st.State != vpnanswer.CmdDone || st.KeyID != after || st.Current != after {
		t.Fatalf("done = %+v", st)
	}
	if st := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStatus, Request: "0123456789abcdef"}); st.State != vpnanswer.CmdUnknown {
		t.Fatalf("a command this node never had: %+v", st)
	}
	again := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyDestroy})
	if c := ask(api.VPNKeyQuery{Node: "jay1", Op: api.VPNKeyCancel, Request: again.Request}); c.State != vpnanswer.CmdCancelled {
		t.Fatalf("cancel = %+v", c)
	}
}

// An unknown operation is an error, never a silent success.
func TestVPNKeyUnknownOperation(t *testing.T) {
	r, _, _ := vpnKeyRuntime(t)
	if _, err := r.localVPNKey(context.Background(), vpnKeyRequest{Op: "restart"}); err == nil {
		t.Fatal("an unknown operation was answered")
	}
}
