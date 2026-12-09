// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/credentials"
)

// compatTokenDefaultExpiry is a new compat token's default lifetime (the
// external-compat contract: bearer 30 days, or never on request).
const compatTokenDefaultExpiry = 30 * 86400

type compatTokenRequest struct {
	name, account, expires string
	// format is bearer or pair; a pair's first refresh goes to refreshFile.
	format, refreshFile string
	purposes, tenants   []string
	cluster, readOnly   bool
}

// compatTokenExpiry reads --expires for a token: default 30 days, "0" for
// never.
func compatTokenExpiry(v string) (int64, error) {
	switch v {
	case "":
		return compatTokenDefaultExpiry, nil
	case "0":
		return 0, nil
	}
	return parseExpires(v)
}

// createCompatToken makes a token here (crypto/rand), sends only its
// digest with add-compat-token, and prints it once.
func createCompatToken(c *cli.Context, g *globals, r compatTokenRequest) error {
	if !lifecycle.ValidID(r.name) {
		return cli.Usagef("--name: a token name of lowercase letters, digits and dashes")
	}
	if r.account != "" && !cliprofile.ValidUsername(r.account) {
		return cli.Usagef("--account %q is not a user name", r.account)
	}
	if r.account != "" && !r.cluster && len(r.tenants) == 0 {
		return cli.Usagef("for another account, give --scope-tenant or --cluster")
	}
	switch r.format {
	case access.CompatTokenBearer:
		if r.refreshFile != "" {
			return cli.Usagef("--refresh-file is for --format pair")
		}
	case access.CompatTokenPair:
		if r.refreshFile == "" {
			return cli.Usagef("--format pair needs --refresh-file: the refresh is written there, never shown")
		}
	default:
		return cli.Usagef("--format %q: bearer or pair", r.format)
	}
	expiresIn, err := compatTokenExpiry(r.expires)
	if err != nil {
		return err
	}
	s, err := openSession(g, c)
	if err != nil {
		return err
	}
	defer s.Close()
	target, err := compatTarget(c, g, s, r.account)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(target.Credentials, func(v access.PublicCredential) bool { return v.ID == r.name }) {
		return fmt.Errorf("%s already has a credential named %s", target.Username, r.name)
	}
	scope, err := compatScope(c, g, s, r.tenants, r.cluster)
	if err != nil {
		return err
	}
	token, digest, err := credentials.NewCompatToken()
	if err != nil {
		return err
	}
	defer clear(token)
	var refreshOut *os.File
	if r.format == access.CompatTokenPair {
		// Created before the change, so a refresh is never added that
		// this computer cannot keep.
		if refreshOut, err = os.OpenFile(r.refreshFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
			return err
		}
		defer refreshOut.Close()
	}
	v := access.Credential{ID: r.name, Method: access.CompatToken, Enabled: true, TokenFormat: r.format, TokenDigest: digest,
		Purposes: r.purposes, Tenants: scope, Cluster: r.cluster, ReadOnly: r.readOnly}
	if expiresIn != 0 {
		v.ExpiresAt = time.Now().Unix() + expiresIn
	}
	if r.cluster {
		v.Tenants = nil
	}
	summary := fmt.Sprintf("user compat create --kind token --format %s --name %s --purpose %s", r.format, r.name, strings.Join(r.purposes, ","))
	if r.account != "" {
		summary += " --account " + r.account
	}
	if _, err = g.send(c, s, change{Summary: summary, Action: control.AddCompatTokenAction, Expected: target.Revision, Payload: access.CompatTokenChange{User: target.ID, Credential: v}}); err != nil {
		if refreshOut != nil {
			_ = refreshOut.Close()
			_ = os.Remove(r.refreshFile)
		}
		return err
	}
	if refreshOut != nil {
		if _, err = refreshOut.Write(append(token, '\n')); err == nil {
			err = refreshOut.Sync()
		}
		if err != nil {
			return fmt.Errorf("pair token %s was added, but its refresh could not be written (delete the token and add it again): %w", r.name, err)
		}
		fmt.Fprintf(c.Err, "pair token %s added to %s; its refresh is in %s. Exchange it with sfcli user compat refresh for an access token\n", r.name, target.Username, r.refreshFile)
		return nil
	}
	fmt.Fprintf(c.Out, "%s\n", token)
	fmt.Fprintf(c.Err, "compat token %s added to %s; it is shown only this once. Use it as the password with user name %s\n", r.name, target.Username, target.Username)
	return nil
}

// compatTarget is the account a compat credential is for: this session's
// own, or account's (a system administrator).
func compatTarget(c *cli.Context, g *globals, s *session, account string) (access.PublicUser, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	if account == "" {
		return s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
	}
	u, err := s.Client.UserCredentials(ctx, s.Target, s.Stored.Session, account)
	if err != nil {
		return access.PublicUser{}, err
	}
	return access.PublicUserOf(u), nil
}

// compatScope is a new compat credential's tenants: those given, or every
// tenant this account belongs to; none with --cluster.
func compatScope(c *cli.Context, g *globals, s *session, tenants []string, cluster bool) ([]string, error) {
	scope := slices.Clone(tenants)
	if cluster {
		return nil, nil
	}
	if len(scope) == 0 {
		ctx, cancel := g.Deadline(c)
		defer cancel()
		list, err := s.Client.Tenants(ctx, s.Target, s.Stored.Session)
		if err != nil {
			return nil, err
		}
		for _, t := range list.Tenants {
			if t.Role != "" {
				scope = append(scope, t.ID)
			}
		}
		if len(scope) == 0 {
			return nil, errors.New("you belong to no tenant; give --scope-tenant, or --cluster as a system administrator")
		}
	}
	slices.Sort(scope)
	return scope, nil
}
