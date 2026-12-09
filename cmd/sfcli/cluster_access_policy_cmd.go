// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// clusterAccessPolicyCommand shows or sets the cluster's access and
// refresh token lifetimes (user account contract (1)).
func clusterAccessPolicyCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "access-policy",
		Short: "Show or set how long access and refresh tokens last",
		Sub:   []*cli.Command{clusterAccessPolicyShowCommand(g), clusterAccessPolicySetCommand(g)},
	}
}

func clusterAccessPolicyShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Short: "Show the access and refresh token lifetimes",
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("show takes no arguments")
			}
			policy, s, err := readAccessPolicy(c, g)
			if err != nil {
				return err
			}
			s.Close()
			return cli.Print(c.Out, g.output.Format(), struct {
				Revision            uint64 `json:"revision"`
				AccessTokenSeconds  int64  `json:"access_token_seconds"`
				RefreshTokenSeconds int64  `json:"refresh_token_seconds"`
			}{policy.Revision, policy.AccessTokenLifetime(), policy.RefreshTokenLifetime()}, func() cli.Rows {
				t := cli.Rows{Header: []string{"access token", "refresh token", "revision"}}
				t.Add(lifetimeText(policy.AccessTokenSeconds, policy.AccessTokenLifetime()), lifetimeText(policy.RefreshTokenSeconds, policy.RefreshTokenLifetime()), policy.Revision)
				return t
			})
		},
	}
}

func clusterAccessPolicySetCommand(g *globals) *cli.Command {
	var f changeFlags
	var change access.AccessPolicyChange
	return &cli.Command{
		Name:  "set",
		Args:  "[--access-token-lifetime D] [--refresh-token-lifetime D]",
		Short: "Change the access or refresh token lifetime (system administrator)",
		Long: fmt.Sprintf(`An access token (from a refresh token or an external token exchange)
lasts --access-token-lifetime, %s to %s, default %s. A refresh token
lasts --refresh-token-lifetime, %s to %s, default %s, and never less than
an access token. D is seconds or a duration (3600, 90m, 24h), or 'default'.
Only the lifetimes given change. New values apply to tokens issued from
now on; tokens already issued keep their expiry.`,
			time.Duration(access.AccessTokenMinSeconds)*time.Second, time.Duration(access.AccessTokenMaxSeconds)*time.Second, time.Duration(access.AccessTokenDefaultSeconds)*time.Second,
			time.Duration(access.RefreshTokenMinSeconds)*time.Second, time.Duration(access.RefreshTokenMaxSeconds)*time.Second, time.Duration(access.RefreshTokenDefaultSeconds)*time.Second),
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, false, false)
			fs.Func("access-token-lifetime", "access token `lifetime` (seconds, a duration or default)", lifetimeFlag(&change.AccessTokenSeconds))
			fs.Func("refresh-token-lifetime", "refresh token `lifetime` (seconds, a duration or default)", lifetimeFlag(&change.RefreshTokenSeconds))
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("set takes only flags")
			}
			if change.AccessTokenSeconds == nil && change.RefreshTokenSeconds == nil {
				return cli.Usagef("give --access-token-lifetime, --refresh-token-lifetime or both")
			}
			policy, s, err := readAccessPolicy(c, g)
			if err != nil {
				return err
			}
			defer s.Close()
			next := policy
			if change.AccessTokenSeconds != nil {
				next.AccessTokenSeconds = *change.AccessTokenSeconds
			}
			if change.RefreshTokenSeconds != nil {
				next.RefreshTokenSeconds = *change.RefreshTokenSeconds
			}
			if !next.Valid() {
				return cli.Usagef("access token lifetime must be %ds to %ds, refresh token lifetime %ds to %ds and not shorter than the access token (now %ds and %ds)",
					access.AccessTokenMinSeconds, access.AccessTokenMaxSeconds, access.RefreshTokenMinSeconds, access.RefreshTokenMaxSeconds, next.AccessTokenLifetime(), next.RefreshTokenLifetime())
			}
			if policy.Revision != 0 && next == policy {
				fmt.Fprintln(c.Out, "the access policy already has these lifetimes")
				return nil
			}
			return g.apply(c, s, accessPolicyChange(f, policy, change), false)
		},
	}
}

func accessPolicyChange(f changeFlags, policy access.AccessPolicy, v access.AccessPolicyChange) change {
	summary := "cluster access-policy set"
	if v.AccessTokenSeconds != nil {
		summary += fmt.Sprintf(" access=%ds", *v.AccessTokenSeconds)
	}
	if v.RefreshTokenSeconds != nil {
		summary += fmt.Sprintf(" refresh=%ds", *v.RefreshTokenSeconds)
	}
	return change{Summary: summary, ID: f.id.Get(), Action: control.AccessPolicyAction, Expected: f.expect(policy.Revision), Payload: v}
}

// readAccessPolicy opens a session and reads the committed policy.
func readAccessPolicy(c *cli.Context, g *globals) (access.AccessPolicy, *session, error) {
	s, err := g.open(c)
	if err != nil {
		return access.AccessPolicy{}, nil, err
	}
	ctx, cancel := g.Deadline(c)
	defer cancel()
	view, err := s.Client.Whoami(ctx, s.Target, s.Stored.Session)
	if err != nil {
		s.Close()
		return access.AccessPolicy{}, nil, err
	}
	if view.Access == nil {
		s.Close()
		return access.AccessPolicy{}, nil, fmt.Errorf("the server is older than the access policy; upgrade it first")
	}
	return *view.Access, s, nil
}

// lifetimeFlag reads seconds, a whole-second duration or "default" (0).
func lifetimeFlag(into **int64) func(string) error {
	return func(v string) error {
		var seconds int64
		if v != "default" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				d, derr := time.ParseDuration(v)
				if derr != nil || d%time.Second != 0 || d <= 0 {
					return fmt.Errorf("%q is not seconds, a duration or default", v)
				}
				n = int64(d / time.Second)
			}
			if n <= 0 {
				return fmt.Errorf("%q is not a positive lifetime", v)
			}
			seconds = n
		}
		*into = &seconds
		return nil
	}
}

// lifetimeText shows a lifetime and whether it is the default.
func lifetimeText(set, effective int64) string {
	text := (time.Duration(effective) * time.Second).String()
	if set == 0 {
		text += " (default)"
	}
	return text
}
