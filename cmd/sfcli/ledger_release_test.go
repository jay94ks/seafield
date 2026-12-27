// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/userauth"
)

// One login sends more than 256 changes: the session the commands open names
// its settled operations for release. A login whose journal is already full
// goes on too.
func TestOneLoginSendsMoreThanTheLedgerHolds(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	operator, err := identity.Create(filepath.Join(root, "operator"))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(operator.Private)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	fixture := newManagedNode(t, ctx, root, "node", operator)
	fixture.EnrollAdmin(access.User{ID: "sys", Username: "operator", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: operator.Public, Enabled: true}}})
	node := fixture.Node()
	secret := filepath.Join(root, "wallet-password")
	if err := os.WriteFile(secret, []byte("wallet secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SFC_WALLET_PASSWORD_FILE", secret)
	for _, args := range [][]string{
		{"key", "import", "ops", filepath.Join(root, "operator", "key.pem")},
		{"context", "add", "prod", "sfcp://" + fixture.Address, "--key", hex.EncodeToString(node.Public[:]), "--user", "operator", "--wallet-key", "ops"},
		{"login"},
	} {
		if code, out, e := sfcli(t, args...); code != 0 {
			t.Fatal(args, code, out, e)
		}
	}
	var notes strings.Builder
	c := &cli.Context{Ctx: ctx, Err: &notes}
	g := &globals{timeout: 20 * time.Second}
	s, err := g.open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Every other change is refused by the server: its record settles as well.
	send := func(i int) error {
		result, err := g.send(c, s, change{Summary: "tenant create", ID: fmt.Sprintf("op-%d", i), Action: "create-tenant", Payload: control.TenantID{ID: fmt.Sprintf("t%d", i/2)}})
		if result != nil && (result.Code == state.Applied) == (i%2 == 0) {
			return nil
		}
		return fmt.Errorf("%+v: %w", result, err)
	}
	// Without release the login stops at 256, as an sfcli before the fix did.
	s.Client.Home = ""
	at := 0
	for ; at < 256; at++ {
		if err := send(at); err != nil {
			t.Fatal(at, err)
		}
	}
	if err := send(at); !errors.Is(err, userauth.ErrOperationJournalFull) {
		t.Fatal("the journal is not full", err)
	}
	s.Close()
	if s, err = g.open(c); err != nil {
		t.Fatal(err)
	}
	for at += 2; at < 700; at++ {
		if err := send(at); err != nil {
			t.Fatal(at, err, notes.String())
		}
	}
	if !strings.Contains(notes.String(), "released from the cluster ledger") {
		t.Fatal("the release is not said", notes.String())
	}
}
