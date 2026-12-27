// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vps"
)

// sfcli provider: external provider accounts (Hostinger, iwinv, ACME CAs)
// in one place. Usage: docs/cli/provider.md, design
// devel/design/provider-accounts.md.

func providerCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "provider",
		Short: "Manage external provider accounts (DNS, VPS, ACME)",
		Long: `An external provider account is connected once and used by every feature
that needs it: DNS records, VPS servers and ACME certificates. The key is
sealed by the voter you are connected to and is never shown again. Only
system administrators can use these commands.`,
		Sub: []*cli.Command{{
			Name:  "account",
			Short: "Provider accounts",
			Sub:   []*cli.Command{providerAccountListCommand(g), providerAccountAddCommand(g, false), providerAccountAddCommand(g, true), providerAccountFeaturesCommand(g), providerAccountRemoveCommand(g)},
		}},
	}
}

func providerAccounts(c *cli.Context, g *globals, s *session, feature string) (api.ProviderAccountsReply, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.QueryProviderAccounts(ctx, s.Target, s.Stored.Session, control.ProviderAccountsQuery{Feature: feature})
}

func providerAccountOf(page control.ProviderAccountsPage, name string) (control.ProviderPublicAccount, bool) {
	i := slices.IndexFunc(page.Accounts, func(a control.ProviderPublicAccount) bool { return a.Name == name })
	if i < 0 {
		return control.ProviderPublicAccount{}, false
	}
	return page.Accounts[i], true
}

type providerAccountRow struct {
	Name         string   `json:"name"`
	Vendor       string   `json:"vendor"`
	Features     []string `json:"features"`
	KeyHint      string   `json:"key_hint,omitempty"`
	TokenExpires string   `json:"token_expires,omitempty"`
	InUse        int      `json:"in_use"`
	UpdatedBy    string   `json:"updated_by"`
	UpdatedAt    string   `json:"updated_at"`
	at           int64
}

func providerAccountListCommand(g *globals) *cli.Command {
	var feature string
	return &cli.Command{
		Name:  "list",
		Short: "List provider accounts",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&feature, "feature", "", "only accounts with this `feature` on (dns, vps-managed, vps-owned, acme)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			if !(control.ProviderAccountsQuery{Feature: feature}).Valid() {
				return cli.Usagef("unknown feature %q", feature)
			}
			r, err := providerAccounts(c, g, s, feature)
			if err != nil {
				return err
			}
			rows := []providerAccountRow{}
			for _, a := range r.Page.Accounts {
				row := providerAccountRow{Name: a.Name, Vendor: a.Vendor, Features: a.Features, InUse: len(a.Uses), UpdatedBy: a.UpdatedBy, UpdatedAt: time.Unix(a.UpdatedAt, 0).UTC().Format(time.RFC3339), at: a.UpdatedAt}
				if a.KeyHint != "" {
					row.KeyHint = "…" + a.KeyHint
				}
				if a.KeyLost {
					row.KeyHint = cmpOr(row.KeyHint, "-") + " (lost: replace the key)"
				}
				if a.TokenExpires > 0 {
					row.TokenExpires = time.Unix(a.TokenExpires, 0).UTC().Format(time.RFC3339)
				}
				rows = append(rows, row)
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"name", "vendor", "features", "key", "token expires", "updated by", "updated"}}
				for _, r := range rows {
					expires := "-"
					if r.TokenExpires != "" {
						expires = r.TokenExpires[:10]
					}
					t.Add(r.Name, r.Vendor, strings.Join(r.Features, ","), cmpOr(r.KeyHint, "-"), expires, r.UpdatedBy, time.Unix(r.at, 0).Local().Format("2006-01-02"))
				}
				return t
			})
		}),
	}
}

// parseProviderFeatures reads a comma list into the sorted list a put
// sends, checked against what vendor offers.
func parseProviderFeatures(vendor, list string) ([]string, error) {
	offered, ok := control.ProviderVendorFeatures(vendor)
	if !ok {
		return nil, cli.Usagef("unknown vendor %q (one of %s)", vendor, strings.Join(control.ProviderVendors(), ", "))
	}
	var out []string
	for _, f := range strings.Split(list, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !slices.Contains(offered, f) {
			return nil, cli.Usagef("%s does not offer feature %q (it offers %s)", vendor, f, strings.Join(offered, ", "))
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	if len(out) == 0 {
		return nil, cli.Usagef("--features needs at least one of %s", strings.Join(offered, ", "))
	}
	return out, nil
}

// readProviderSecret reads one line of secret from file, from standard
// input when it is not a terminal, or from a hidden prompt.
func readProviderSecret(c *cli.Context, file, what string) ([]byte, error) {
	var raw []byte
	var err error
	switch {
	case file != "":
		raw, err = readSecretFile(file, 257)
	case !stdinTerminal(c):
		raw, err = readLimited(c.In, 257)
	default:
		raw, err = promptHidden(c, what+": ")
	}
	if err != nil {
		return nil, err
	}
	v := bytes.TrimRight(raw, "\r\n")
	if len(v) == 0 || len(v) > 256 || bytes.ContainsAny(v, "\r\n\x00") {
		clear(raw)
		return nil, fmt.Errorf("the %s must be one line of 1 to 256 bytes", strings.ToLower(what))
	}
	return v, nil
}

// providerAccountAddCommand is "add" (a new account) or "rotate-key" (a new
// key for an existing one).
func providerAccountAddCommand(g *globals, rotate bool) *cli.Command {
	var id cli.IDFlag
	var vendor, features, accessKey, secretFile, expires, email string
	var agree bool
	name, short := "add", "Connect a provider account"
	if rotate {
		name, short = "rotate-key", "Replace an account's key"
	}
	return &cli.Command{
		Name:  name,
		Args:  "NAME",
		Short: short,
		Long: `The key depends on the vendor:
  hostinger            the API token, from --secret-file, standard input or a prompt
  iwinv                --access-key, and the secret key from --secret-file, standard input or a prompt
  letsencrypt(-staging) nothing; the voter makes the ACME account key. With
                       --access-key (an EAB key ID) the EAB HMAC key is read like a secret.

--token-expires is when the provider's token stops working (YYYY-MM-DD);
the web reminds the account's owner 14, 3 and 1 days before.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.StringVar(&accessKey, "access-key", "", "the provider's access `KEY` (iwinv), or an ACME EAB key ID")
			fs.StringVar(&secretFile, "secret-file", "", "read the token or secret key from `FILE` (default: standard input or a prompt)")
			fs.StringVar(&expires, "token-expires", "", "when the token stops working, `YYYY-MM-DD` (\"none\" clears it)")
			if !rotate {
				fs.StringVar(&vendor, "vendor", "", "provider (`"+strings.Join(control.ProviderVendors(), ", ")+"`)")
				fs.StringVar(&features, "features", "", "comma list of `features` to turn on (dns, vps-managed, vps-owned, acme)")
				fs.StringVar(&email, "email", "", "ACME account contact `EMAIL`")
				fs.BoolVar(&agree, "agree-tos", false, "agree to the ACME CA's terms of service")
			}
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || !vps.ValidAccountName(args[0]) {
				return cli.Usagef("%s needs one account name (1-32 lower-case letters, digits and hyphens)", name)
			}
			account := args[0]
			r, err := providerAccounts(c, g, s, "")
			if err != nil {
				return err
			}
			old, exists := providerAccountOf(r.Page, account)
			if !rotate && exists {
				return fmt.Errorf("account %s already exists; use 'sfcli provider account rotate-key' or 'features'", account)
			}
			if rotate && !exists {
				return fmt.Errorf("account %s does not exist", account)
			}
			put := control.ProviderAccountPut{Name: account, Vendor: vendor, TokenExpires: old.TokenExpires, ACME: old.ACME}
			if rotate {
				put.Vendor, put.Features = old.Vendor, old.Features
				if put.ACME != nil {
					// A new account key is registered with the CA again.
					v := *put.ACME
					v.AccountURL = ""
					put.ACME = &v
				}
			} else {
				if put.Features, err = parseProviderFeatures(vendor, features); err != nil {
					return err
				}
			}
			acme := control.ProviderACMEVendor(put.Vendor)
			if !rotate && acme {
				if !agree {
					return cli.Usagef("an ACME account needs --agree-tos")
				}
				put.ACME = &control.ProviderACMEInfo{Email: email, AgreedAt: time.Now().Unix()}
			} else if !rotate && (email != "" || agree) {
				return cli.Usagef("--email and --agree-tos are for ACME accounts")
			}
			switch expires {
			case "":
			case "none":
				put.TokenExpires = 0
			default:
				t, err := time.Parse("2006-01-02", expires)
				if err != nil {
					return cli.Usagef("--token-expires is YYYY-MM-DD or none")
				}
				put.TokenExpires = t.Unix()
			}
			in := userauth.ProviderCredentialInput{Account: account, Vendor: put.Vendor}
			v, isVPS := vps.Lookup(put.Vendor)
			switch {
			case acme && accessKey == "":
				// no EAB: the voter makes the account key alone
			case acme:
				in.AccessKey = []byte(accessKey)
				if in.SecretKey, err = readProviderSecret(c, secretFile, "EAB HMAC key"); err != nil {
					return err
				}
			case isVPS && v.TokenOnly:
				if accessKey != "" {
					return cli.Usagef("%s uses one API token; give it with --secret-file, standard input or the prompt", put.Vendor)
				}
				if in.AccessKey, err = readProviderSecret(c, secretFile, "API token"); err != nil {
					return err
				}
			default:
				if accessKey == "" || len(accessKey) > 256 {
					return cli.Usagef("--access-key is required for %s", put.Vendor)
				}
				in.AccessKey = []byte(accessKey)
				if in.SecretKey, err = readProviderSecret(c, secretFile, "Secret key"); err != nil {
					return err
				}
			}
			defer clear(in.SecretKey)
			if isVPS && v.TokenOnly {
				defer clear(in.AccessKey) // read secret material, not a flag value
			}
			op := id.Get()
			in.Request = op
			in.Revision, in.RevisionKnown = r.Page.Revision, true
			ctx, cancel := g.Deadline(c)
			sealed, err := s.Client.SealProviderCredential(ctx, s.Target, s.Stored.Session, in)
			cancel()
			if err != nil {
				return fmt.Errorf("the server could not seal the key (connect to a voter server as a system administrator): %w", err)
			}
			put.Credential = &sealed
			impact := fmt.Sprintf("Connect %s account %s with %s.", put.Vendor, account, strings.Join(put.Features, ", "))
			if rotate {
				impact = fmt.Sprintf("Replace the key of account %s. The old key is no longer used; keys the web borrowed are dropped, and a VPS account gets a new SSH key to register again.", account)
			}
			return g.sendAndPrint(c, s, impact, change{ID: op, Summary: "provider account " + name + " " + account, Action: control.PutProviderAccountAction, Expected: r.Page.Revision, Payload: put})
		}),
	}
}

func providerAccountFeaturesCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var features string
	return &cli.Command{
		Name:  "features",
		Args:  "NAME",
		Short: "Turn an account's features on or off",
		Long:  `--features is the whole new list. A feature something still uses (a VPS server, a DNS domain, a certificate) cannot be turned off.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the account list is still at this `revision`")
			fs.StringVar(&features, "features", "", "comma list of the `features` to have on")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || !vps.ValidAccountName(args[0]) {
				return cli.Usagef("features needs one account name")
			}
			r, err := providerAccounts(c, g, s, "")
			if err != nil {
				return err
			}
			old, exists := providerAccountOf(r.Page, args[0])
			if !exists {
				return fmt.Errorf("account %s does not exist", args[0])
			}
			list, err := parseProviderFeatures(old.Vendor, features)
			if err != nil {
				return err
			}
			for _, u := range old.Uses {
				if !slices.Contains(list, u.Feature) {
					return fmt.Errorf("feature %s of account %s is still used by the web (%s)", u.Feature, args[0], u.Ref)
				}
			}
			expected, _ := revision.Resolve(func() (uint64, error) { return r.Page.Revision, nil })
			impact := fmt.Sprintf("Set the features of account %s to %s (was %s).", args[0], strings.Join(list, ", "), strings.Join(old.Features, ", "))
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "provider account features " + args[0], Action: control.PutProviderAccountAction, Expected: expected,
				Payload: control.ProviderAccountPut{Name: args[0], Vendor: old.Vendor, Features: list, TokenExpires: old.TokenExpires, ACME: old.ACME}})
		}),
	}
}

func providerAccountRemoveCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "remove",
		Args:  "NAME",
		Short: "Disconnect a provider account",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "only if the account list is still at this `revision`")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 || !vps.ValidAccountName(args[0]) {
				return cli.Usagef("remove needs one account name")
			}
			r, err := providerAccounts(c, g, s, "")
			if err != nil {
				return err
			}
			a, exists := providerAccountOf(r.Page, args[0])
			if !exists {
				return fmt.Errorf("account %s does not exist", args[0])
			}
			if len(a.Uses) != 0 {
				return errors.New("account " + args[0] + " is still used by the web (" + a.Uses[0].Ref + "); change that first")
			}
			expected, _ := revision.Resolve(func() (uint64, error) { return r.Page.Revision, nil })
			impact := fmt.Sprintf("Disconnect account %s and forget its sealed key. VPS servers using it must be deleted or detached first.", args[0])
			return g.sendAndPrint(c, s, impact, change{ID: id.Get(), Summary: "provider account remove " + args[0], Action: control.RemoveProviderAccountAction, Expected: expected,
				Payload: control.ProviderAccountSelection{Name: args[0]}})
		}),
	}
}
