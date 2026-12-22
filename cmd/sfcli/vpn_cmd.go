// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// vpnCommand is `sfcli vpn`: the VPN access keys of an account. A key is the
// public half of a WireGuard key pair the user made on their own device
// (`wg genkey | tee private | wg pubkey`); the cluster never makes or holds
// the private half.
func vpnCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "vpn",
		Short: "VPN access keys, virtual apps and client addresses",
		Sub:   []*cli.Command{vpnKeyCommand(g), vpnAppCommand(g), vpnAddressCommand(g), vpnConfigCommand(g), vpnServerKeyCommand(g)},
	}
}

func vpnKeyCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "key",
		Short: "Register, list and revoke VPN access keys (the public half of a key pair made on your device)",
		Sub:   []*cli.Command{vpnKeyAddCommand(g), vpnKeyListCommand(g), vpnKeyRevokeCommand(g)},
	}
}

// parseVPNPublicKey reads a WireGuard public key: 44 base64 characters (what
// `wg pubkey` prints), as the argument or from a file.
func parseVPNPublicKey(v string) ([32]byte, error) {
	var k [32]byte
	text := strings.TrimSpace(v)
	if raw, err := os.ReadFile(v); err == nil {
		text = strings.TrimSpace(string(raw))
	}
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(raw) != 32 {
		return k, cli.Usagef("the public key is 44 base64 characters (the output of `wg pubkey`), or a file holding them")
	}
	copy(k[:], raw)
	if k == ([32]byte{}) {
		return k, cli.Usagef("the public key is all zeros")
	}
	return k, nil
}

func vpnKeyAddCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var name, label, expires, user string
	return &cli.Command{
		Name:  "add",
		Args:  "PUBLIC_KEY --name NAME",
		Short: "Register a VPN access key (the output of `wg pubkey`, or a file holding it)",
		Long: `Registers the public key of a WireGuard key pair you made on your own device.
Only the public key is sent; the cluster never sees the private key. A key can
belong to one account only. An account holds at most 16.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "change only if the account is still at this `revision`")
			fs.StringVar(&name, "name", "", "the key's `name` (lowercase letters, digits and dashes)")
			fs.StringVar(&label, "label", "", "an alias to show in lists, such as the device")
			fs.StringVar(&expires, "expires", "", "stop honouring the key after this long, such as 90d or 12h (default: never)")
			fs.StringVar(&user, "account", "", "another `user`'s (system administrator)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 || !lifecycle.ValidID(name) || user != "" && !cliprofile.ValidUsername(user) {
				return cli.Usagef("expected PUBLIC_KEY --name NAME [--label TEXT] [--expires 90d] [--account NAME]")
			}
			key, err := parseVPNPublicKey(args[0])
			if err != nil {
				return err
			}
			var expiresIn int64
			if expires != "" {
				if expiresIn, err = parseExpires(expires); err != nil {
					return err
				}
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			target, err := readCompatUser(c, g, s, user)
			if err != nil {
				return err
			}
			rev, err := revision.Resolve(func() (uint64, error) { return target.Revision, nil })
			if err != nil {
				return err
			}
			v := access.Credential{ID: name, Method: access.VPNKey, PublicKey: key, Enabled: true, Label: label}
			if expiresIn != 0 {
				v.ExpiresAt = time.Now().Unix() + expiresIn
			}
			summary := "vpn key add --name " + name
			if user != "" {
				summary += " --account " + user
			}
			if _, err = g.send(c, s, change{Summary: summary, ID: id.Get(), Action: control.AddVPNKeyAction, Expected: rev, Payload: access.VPNKeyChange{User: target.ID, Credential: v}}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "VPN key %s registered for %s\n", name, target.Username)
			return nil
		}),
	}
}

type vpnKeyRow struct {
	ID        string
	Label     string `json:",omitempty"`
	PublicKey string
	ExpiresAt int64 `json:",omitempty"`
	Enabled   bool
}

func vpnKeyRows(u access.PublicUser) []vpnKeyRow {
	var out []vpnKeyRow
	for _, v := range u.Credentials {
		if v.Method == access.VPNKey {
			out = append(out, vpnKeyRow{ID: v.ID, Label: v.Label, PublicKey: base64.StdEncoding.EncodeToString(v.PublicKey[:]), ExpiresAt: v.ExpiresAt, Enabled: v.Enabled})
		}
	}
	return out
}

func vpnKeyListCommand(g *globals) *cli.Command {
	var user string
	return &cli.Command{
		Name:  "list",
		Short: "List your VPN access keys: name, alias, public key, expiry",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&user, "account", "", "another `user`'s (system administrator)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 0 || user != "" && !cliprofile.ValidUsername(user) {
				return cli.Usagef("expected [--account NAME]")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			u, err := readCompatUser(c, g, s, user)
			if err != nil {
				return err
			}
			rows := vpnKeyRows(u)
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				w := cli.Rows{Header: []string{"name", "alias", "public key", "expires", "enabled"}}
				for _, r := range rows {
					exp := "never"
					if r.ExpiresAt != 0 {
						exp = time.Unix(r.ExpiresAt, 0).Format(time.RFC3339)
					}
					w.Add(r.ID, r.Label, r.PublicKey, exp, r.Enabled)
				}
				return w
			})
		}),
	}
}

func vpnKeyRevokeCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var user string
	return &cli.Command{
		Name:  "revoke",
		Args:  "NAME [--account NAME]",
		Short: "Revoke a VPN access key: it stops attaching at once",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "change only if the account is still at this `revision`")
			fs.StringVar(&user, "account", "", "another `user`'s (system administrator)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 || !lifecycle.ValidID(args[0]) || user != "" && !cliprofile.ValidUsername(user) {
				return cli.Usagef("expected NAME [--account NAME]")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			target, err := readCompatUser(c, g, s, user)
			if err != nil {
				return err
			}
			rev, err := revision.Resolve(func() (uint64, error) { return target.Revision, nil })
			if err != nil {
				return err
			}
			summary := "vpn key revoke " + args[0]
			if user != "" {
				summary += " --account " + user
			}
			if err = g.Prompter(c).Confirm("Revoke VPN key " + args[0] + " of " + target.Username + "?"); err != nil {
				return err
			}
			if _, err = g.send(c, s, change{Summary: summary, ID: id.Get(), Action: control.DeleteVPNKeyAction, Expected: rev, Payload: access.VPNKeyDelete{User: target.ID, Credential: args[0]}}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "VPN key %s of %s revoked\n", args[0], target.Username)
			return releaseRevokedKeyAddresses(g, c, s, target, args[0])
		}),
	}
}

// releaseRevokedKeyAddresses gives back the client addresses a revoked key
// held (in the tenant named by --tenant; a system administrator without it
// reads every tenant). It is a mechanical second step of the revoke: the
// revoke is already committed, so a failure here is reported, not undone, and
// `vpn address release` finishes it.
func releaseRevokedKeyAddresses(g *globals, c *cli.Context, s *session, target access.PublicUser, key string) error {
	page, err := g.vpnPage(c, s, g.tenant)
	if err != nil {
		fmt.Fprintf(c.Out, "the key's client addresses stay reserved (%v); free them with `sfcli --tenant T vpn address release APP %s`\n", err, key)
		return nil
	}
	expected := page.AddressRevision
	for _, a := range page.Addresses {
		if a.User != target.ID || a.Credential != key {
			continue
		}
		if _, err := g.send(c, s, change{ID: cli.NewID(), Summary: "vpn address release " + a.App + " " + key, Action: control.ReleaseVPNAddressAction, Expected: expected, Payload: control.VPNAddressRelease{Tenant: a.Tenant, App: a.App, User: a.User, Credential: a.Credential}}); err != nil {
			return fmt.Errorf("the key is revoked, but releasing its address in %s/%s failed: %w", a.Tenant, a.App, err)
		}
		expected++
		fmt.Fprintf(c.Out, "address %s of %s/%s released\n", a.Address, a.Tenant, a.App)
	}
	return nil
}
