// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/userauth"
)

// user compat: passwords for tools that cannot log in to the cluster
// (external-compat contract (2), docs/reference/client-authentication.md).

func userCompatCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "compat",
		Short: "Set, list or delete your passwords and tokens for external tools (docker login)",
		Sub:   []*cli.Command{userCompatCreateCommand(g), userCompatListCommand(g), userCompatDeleteCommand(g), userCompatRefreshCommand(g), userCompatKeysCommand(g), userCompatExchangeCommand(g)},
	}
}

// parseExpires reads "90d", "12h" or "30m" as seconds.
func parseExpires(v string) (int64, error) {
	if strings.HasSuffix(v, "d") {
		n, err := strconv.ParseInt(strings.TrimSuffix(v, "d"), 10, 64)
		if err != nil || n <= 0 || n > 3650 {
			return 0, cli.Usagef("--expires %q: give days like 90d, or hours like 12h", v)
		}
		return n * 86400, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute {
		return 0, cli.Usagef("--expires %q: give days like 90d, or hours like 12h", v)
	}
	return int64(d / time.Second), nil
}

func compatPurposes(v string) ([]string, error) {
	if v == access.CompatAllPurposes {
		return []string{v}, nil
	}
	list := strings.Split(v, ",")
	slices.Sort(list)
	if len(slices.Compact(slices.Clone(list))) != len(list) {
		return nil, cli.Usagef("--purpose repeats a purpose")
	}
	for _, p := range list {
		if !slices.Contains(access.CompatPurposes, p) {
			return nil, cli.Usagef("--purpose %q: one of %s, or *", p, strings.Join(access.CompatPurposes, ", "))
		}
	}
	return list, nil
}

// compatID is the credential a new compat password goes in: the one it
// replaces (it covers the same purposes), else a new name.
func compatID(u access.PublicUser, purposes []string) (string, error) {
	var replace []string
	for _, v := range u.Credentials {
		if v.Method != access.CompatPassword {
			continue
		}
		if slices.Contains(v.Purposes, access.CompatAllPurposes) || slices.Contains(purposes, access.CompatAllPurposes) || slices.ContainsFunc(v.Purposes, func(p string) bool { return slices.Contains(purposes, p) }) {
			replace = append(replace, v.ID)
		}
	}
	switch len(replace) {
	case 0:
	case 1:
		return replace[0], nil
	default:
		return "", fmt.Errorf("these purposes are covered by %s; delete all but one first (sfcli user compat delete)", strings.Join(replace, " and "))
	}
	name := "compat-" + strings.Join(purposes, "-")
	if purposes[0] == access.CompatAllPurposes {
		name = "compat-all"
	}
	for i := 2; slices.ContainsFunc(u.Credentials, func(v access.PublicCredential) bool { return v.ID == name }); i++ {
		name = fmt.Sprintf("compat-%d", i)
	}
	return name, nil
}

func userCompatCreateCommand(g *globals) *cli.Command {
	var kind, purpose, expires, node, name, account, format, refreshFile string
	var issuer, audience, keyFile, kid, maxLifetime string
	var claims stringList
	var tenants stringList
	var clusterScope, readOnly, generate bool
	return &cli.Command{
		Name:  "create",
		Args:  "--kind password|token|federation --purpose registry[,s3,sftp]|* [--scope-tenant NAME...|--cluster]",
		Short: "Set your compat password, or add a compat token, for external tools",
		Long: `Set the password external tools use with your user name, for one or more
purposes: registry (docker login), s3, sftp, or * for every one. It is read
from the terminal or standard input (6 characters or more, not starting
with sfr_, not your account password), or made for you with --generate and
shown once. It opens only the listed tenants (default: every tenant you
belong to) or, for a system administrator, the cluster (--cluster), and
always only what your roles allow now. Your cluster sessions stay.

With --kind token it adds a compat token named --name instead: this
computer makes a random sfr_ token and shows it once; the cluster keeps
only its SHA-256. An account holds up to 20 tokens, each deleted on its
own, and they may share purposes. Use it as the password with your user
name (docker login -u NAME --password-stdin). It stops working after
--expires (default 30d; 0 for never). A system administrator may add one
to another account with --account (an automation account, for example),
naming --scope-tenant or --cluster.

With --format pair the token is a refresh written to --refresh-file (never
shown): exchange it with "sfcli user compat refresh" for an access token
that lasts the cluster's access token lifetime, and use that as the
password. Every exchange replaces the refresh in the file; a refresh used
again after it was replaced turns the token off.

With --kind federation it adds a trust rule named --name for an outside
issuer's JWTs (a CI's OIDC tokens) instead: --issuer (the JWT's iss),
--audience (a value its aud must hold), --claim NAME=VALUE rules (a sub
rule is required; VALUE* matches a prefix), and the issuer's public keys
from --key-file (a JWK, with --kid if it has none, or a JWKS document).
Keys are registered here beforehand; the cluster never fetches them.
Exchange a JWT with "sfcli user compat exchange"; --max-lifetime caps the
access token it gives.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&kind, "kind", "password", "compat credential `kind`: password or token")
			fs.StringVar(&name, "name", "", "token: its `name` (an ID, unique in the account)")
			fs.StringVar(&account, "account", "", "token: add it to another `user` (system administrator)")
			fs.StringVar(&format, "format", access.CompatTokenBearer, "token: `bearer` (used as the password) or pair (a refresh exchanged for access tokens)")
			fs.StringVar(&refreshFile, "refresh-file", "", "pair token: new `file` that receives the refresh")
			fs.StringVar(&issuer, "issuer", "", "federation: the JWT `issuer` (iss)")
			fs.StringVar(&audience, "audience", "", "federation: a `value` the JWT's aud must hold")
			fs.Var(&claims, "claim", "federation: `NAME=VALUE` the JWT must carry (VALUE* = prefix; repeat; sub required)")
			fs.StringVar(&keyFile, "key-file", "", "federation: JWK or JWKS `file` with the issuer's public keys")
			fs.StringVar(&kid, "kid", "", "federation: the `kid` of a single JWK that has none")
			fs.StringVar(&maxLifetime, "max-lifetime", "", "federation: cap on the access token it gives (10m, 1h)")
			fs.StringVar(&purpose, "purpose", "", "`purposes`, separated by commas, or * for all")
			fs.Var(&tenants, "scope-tenant", "a `tenant` it opens (repeat; default: every tenant you belong to)")
			fs.BoolVar(&clusterScope, "cluster", false, "it opens the cluster instead of tenants (system administrator)")
			fs.BoolVar(&readOnly, "read-only", false, "read only (registry: pull only)")
			fs.StringVar(&expires, "expires", "", "it stops working after this `long` (90d, 12h); default never for a password, 30d for a token, 0 for never")
			fs.BoolVar(&generate, "generate", false, "make a password and show it once")
			fs.StringVar(&node, "node", "", "voter `node` that stores it (default: the one you are connected to)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("expected no arguments")
			}
			if kind != "password" && kind != "token" && kind != "federation" {
				return cli.Usagef("--kind %q: password, token or federation", kind)
			}
			federationFlags := issuer != "" || audience != "" || len(claims) > 0 || keyFile != "" || kid != "" || maxLifetime != ""
			if federationFlags && kind != "federation" {
				return cli.Usagef("--issuer, --audience, --claim, --key-file, --kid and --max-lifetime are for --kind federation")
			}
			purposes, err := compatPurposes(purpose)
			if err != nil {
				return err
			}
			if clusterScope && len(tenants) > 0 {
				return cli.Usagef("give --scope-tenant or --cluster, not both")
			}
			if kind == "federation" {
				if generate || node != "" || format != access.CompatTokenBearer || refreshFile != "" {
					return cli.Usagef("--generate, --node, --format and --refresh-file are not for a federation rule")
				}
				return createCompatFederation(c, g, compatFederationRequest{name: name, account: account, expires: expires, issuer: issuer, audience: audience, keyFile: keyFile, kid: kid,
					maxLifetime: maxLifetime, claims: claims, purposes: purposes, tenants: tenants, cluster: clusterScope, readOnly: readOnly})
			}
			if kind == "token" {
				if generate || node != "" {
					return cli.Usagef("--generate and --node are for a password; a token is always made here")
				}
				return createCompatToken(c, g, compatTokenRequest{name: name, account: account, format: format, refreshFile: refreshFile, purposes: purposes, tenants: tenants, cluster: clusterScope, readOnly: readOnly, expires: expires})
			}
			if name != "" || account != "" || format != access.CompatTokenBearer || refreshFile != "" {
				return cli.Usagef("--name, --account, --format and --refresh-file are for --kind token")
			}
			var expiresIn int64
			if expires != "" {
				if expiresIn, err = parseExpires(expires); err != nil {
					return err
				}
			}
			var password []byte
			defer func() { clear(password) }()
			if generate {
				raw := make([]byte, 24)
				if _, err = rand.Read(raw); err != nil {
					return err
				}
				password = []byte(base64.RawURLEncoding.EncodeToString(raw))
				clear(raw)
				if !credentials.ValidCompatPassword(password) {
					// A generated value never starts with sfr_ in practice;
					// refuse rather than show one that would not work.
					return errors.New("generated a password that cannot be used; run the command again")
				}
			} else {
				if password, err = readNewPassword(c, g); err != nil {
					return err
				}
				if !credentials.ValidCompatPassword(password) {
					return fmt.Errorf("a compat password has %d characters or more, does not start with %s and has no line breaks", credentials.MinCompatPassword, credentials.CompatTokenPrefix)
				}
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			owner := s.Target
			if node != "" {
				id, err := g.node(c, s, node)
				if err != nil {
					return err
				}
				found := false
				for _, p := range s.Client.Peers {
					if p.ID == id {
						owner, found = p, true
					}
				}
				if !found {
					return fmt.Errorf("node %s is not in this context", node)
				}
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			me, err := s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
			if err != nil {
				return err
			}
			scope := []string(tenants)
			if !clusterScope && len(scope) == 0 {
				list, err := s.Client.Tenants(ctx, s.Target, s.Stored.Session)
				if err != nil {
					return err
				}
				for _, t := range list.Tenants {
					if t.Role != "" {
						scope = append(scope, t.ID)
					}
				}
				if len(scope) == 0 {
					return errors.New("you belong to no tenant; give --scope-tenant, or --cluster as a system administrator")
				}
			}
			slices.Sort(scope)
			id, err := compatID(me, purposes)
			if err != nil {
				return err
			}
			r := credentials.CompatRequest{Schema: 1, Cluster: s.Client.Cluster, Owner: [32]byte(owner.Key), User: me.ID, Username: me.Username, Credential: id, ExpectedUserRevision: me.Revision, At: time.Now().Unix(), Purposes: purposes, Tenants: scope, ClusterScope: clusterScope, ReadOnly: readOnly}
			if expiresIn != 0 {
				r.ExpiresAt = r.At + expiresIn
			}
			if _, err = rand.Read(r.Operation[:]); err != nil {
				return err
			}
			fact, err := s.Client.StageCompatPassword(ctx, owner, s.Stored.Session, r, password)
			var code *userauth.Error
			if errors.As(err, &code) && code.Code == userauth.CodeCompatSameAsAccount {
				return errors.New("that is your account password; a compat password must differ from it")
			}
			if err != nil && (!errors.As(err, &code) || code.Code == "transport" || code.Code == "credential-write-unknown") {
				// The write may have landed: ask once, never send it again.
				fact, err = s.Client.ObserveCompatPassword(ctx, owner, s.Stored.Session, r)
			}
			if err != nil {
				return fmt.Errorf("%s could not store the password: %w", owner.ID, err)
			}
			summary := fmt.Sprintf("user compat create --purpose %s (%s)", strings.Join(purposes, ","), id)
			if _, err = g.send(c, s, change{Summary: summary, Action: control.SetCompatPasswordAction, Expected: r.ExpectedUserRevision, Payload: fact}); err != nil {
				return err
			}
			if generate {
				fmt.Fprintf(c.Out, "%s\n", password)
				fmt.Fprintf(c.Err, "compat password %s set for %s; it is shown only this once\n", id, me.Username)
				return nil
			}
			fmt.Fprintf(c.Out, "compat password %s set for %s\n", id, me.Username)
			return nil
		}),
	}
}

type compatRow struct {
	ID        string
	Kind      string
	Enabled   bool
	Purposes  []string
	Tenants   []string `json:",omitempty"`
	Cluster   bool     `json:",omitempty"`
	ReadOnly  bool     `json:",omitempty"`
	ExpiresAt int64    `json:",omitempty"`
	Revision  uint64   `json:",omitempty"`
}

func compatRows(u access.PublicUser) []compatRow {
	var out []compatRow
	for _, v := range u.Credentials {
		if v.Method == access.CompatPassword || v.Method == access.CompatToken || v.Method == access.CompatFederation {
			kind := "password"
			if v.Method == access.CompatToken {
				kind = "token"
				if v.TokenFormat == access.CompatTokenPair {
					kind = "pair token"
				}
			}
			if v.Method == access.CompatFederation {
				kind = "federation"
			}
			out = append(out, compatRow{ID: v.ID, Kind: kind, Enabled: v.Enabled, Purposes: v.Purposes, Tenants: v.Tenants, Cluster: v.Cluster, ReadOnly: v.ReadOnly, ExpiresAt: v.ExpiresAt, Revision: v.Revision})
		}
	}
	return out
}

func readCompatUser(c *cli.Context, g *globals, s *session, username string) (access.PublicUser, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	if username == "" {
		return s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
	}
	u, err := s.Client.UserCredentials(ctx, s.Target, s.Stored.Session, username)
	return access.PublicUserOf(u), err
}

func userCompatListCommand(g *globals) *cli.Command {
	var user string
	return &cli.Command{
		Name:  "list",
		Short: "List compat passwords and tokens: purposes, scope, expiry (never the secret)",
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
			rows := compatRows(u)
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				w := cli.Rows{Header: []string{"id", "kind", "purposes", "scope", "read-only", "expires", "enabled"}}
				for _, r := range rows {
					scope := strings.Join(r.Tenants, ",")
					if r.Cluster {
						scope = "cluster"
					}
					exp := "never"
					if r.ExpiresAt != 0 {
						exp = time.Unix(r.ExpiresAt, 0).Format(time.RFC3339)
					}
					w.Add(r.ID, r.Kind, strings.Join(r.Purposes, ","), scope, r.ReadOnly, exp, r.Enabled)
				}
				return w
			})
		}),
	}
}

func userCompatDeleteCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	var user, tenant string
	return &cli.Command{
		Name:  "delete",
		Args:  "ID [--account NAME] [--scope-tenant NAME]",
		Short: "Delete a compat password or token (yours, or any as a system administrator)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "change only if the account is still at this `revision`")
			fs.StringVar(&user, "account", "", "another `user`'s (system administrator)")
			fs.StringVar(&tenant, "scope-tenant", "", "remove only this `tenant` from its scope (it is deleted when none is left)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 || !lifecycle.ValidID(args[0]) || user != "" && !cliprofile.ValidUsername(user) || tenant != "" && !lifecycle.ValidID(tenant) {
				return cli.Usagef("expected ID [--account NAME] [--scope-tenant NAME]")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			var target access.PublicUser
			if user == "" {
				target, err = s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
			} else {
				var u access.User
				// Another account's record: a system administrator reads it.
				if u, err = s.Client.UserCredentials(ctx, s.Target, s.Stored.Session, user); err == nil {
					target = access.PublicUserOf(u)
				}
			}
			if err != nil {
				return err
			}
			rev, err := revision.Resolve(func() (uint64, error) { return target.Revision, nil })
			if err != nil {
				return err
			}
			summary := "user compat delete " + args[0]
			if user != "" {
				summary += " --account " + user
			}
			if tenant != "" {
				summary += " --scope-tenant " + tenant
			}
			if err = g.Prompter(c).Confirm("Delete compat credential " + args[0] + " of " + target.Username + "?"); err != nil {
				return err
			}
			if _, err = g.send(c, s, change{Summary: summary, ID: id.Get(), Action: control.DeleteCompatCredentialAction, Expected: rev, Payload: access.CompatCredentialDelete{User: target.ID, Credential: args[0], Tenant: tenant}}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "compat credential %s of %s deleted\n", args[0], target.Username)
			return nil
		}),
	}
}
