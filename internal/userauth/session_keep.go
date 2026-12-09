// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// CLISessionSeconds is the session length sfcli asks for a password or
// token login on a cluster that renews sessions (user account contract
// (1)): short, since sfcli renews it while it is used.
const CLISessionSeconds = 300

// renewLead is how long before its expiry a session in use is renewed,
// and how recently renewed a session is used as it is.
const renewLead = 60 * time.Second

// Renewable reports whether stored's session renews: a password or token
// login made while the cluster renews sessions (it carries AuthAt), with
// no user approval (a renewal carries none), or a private-key login with
// a wallet key (it logs in again with that key and the same session key).
// A pending logout renews nothing.
func Renewable(stored Stored) bool {
	if stored.Pending != nil {
		return false
	}
	return stored.LoginKey != "" || stored.Session.AuthAt != 0 && stored.Session.Approval == nil
}

// RenewStored renews stored's session when it is renewable and was issued
// more than a minute ago, and saves the new one in the wallet in its place.
// It returns stored unchanged when there is nothing to renew, and the
// server's refusal when it would not; the old session stays usable until
// it expires either way.
func (c Client) RenewStored(ctx context.Context, peer sfcp.Peer, stored Stored) (Stored, error) {
	if !Renewable(stored) || time.Since(time.Unix(stored.Session.IssuedAt, 0)) < renewLead {
		return stored, nil
	}
	return c.renewStored(ctx, peer, stored)
}

// RenewNearExpiry renews stored's session when it is renewable and expires
// within a minute, and saves the new one in the wallet. A command that
// runs longer than its session (a deploy waiting until the app is healthy)
// calls it before each request, so the wait outlives a 5-minute CLI
// session as a run of short commands would. It returns stored unchanged
// when there is nothing to renew.
func (c Client) RenewNearExpiry(ctx context.Context, peer sfcp.Peer, stored Stored) (Stored, error) {
	if !Renewable(stored) || time.Until(time.Unix(stored.Session.ExpiresAt, 0)) > renewLead {
		return stored, nil
	}
	return c.renewStored(ctx, peer, stored)
}

func (c Client) renewStored(ctx context.Context, peer sfcp.Peer, stored Stored) (Stored, error) {
	c.Self = stored.Self
	var next access.Session
	var err error
	if stored.LoginKey != "" {
		next, err = c.loginAgain(ctx, peer, stored)
	} else {
		next, err = c.RenewSession(ctx, peer, stored.Session, c.SessionLifetime)
	}
	if err != nil {
		return stored, err
	}
	if c.Credentials != nil {
		if err = c.Credentials.activate(c, stored.Username, next); err != nil {
			return stored, err
		}
	}
	stored.Session = next
	return stored, nil
}

// KeepRenewed renews stored's session a minute before each expiry until ctx
// ends, saving each and handing it to each (which sends it on the open
// stream, ContainerChannel.Renew or NodeShellChannel.Renew). It returns
// when the session is not renewable, ctx ends, or a renewal or each fails;
// the stream then ends with the session it has.
func (c Client) KeepRenewed(ctx context.Context, peer sfcp.Peer, stored Stored, each func(access.Session) error) error {
	if !Renewable(stored) {
		return nil
	}
	for {
		// A minute ahead, or halfway for a session shorter than two.
		life := time.Duration(stored.Session.ExpiresAt-stored.Session.IssuedAt) * time.Second
		wait := time.Until(time.Unix(stored.Session.ExpiresAt, 0)) - min(renewLead, life/2)
		timer := time.NewTimer(max(wait, 0))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		call, done := context.WithTimeout(ctx, 30*time.Second)
		next, err := c.renewStored(call, peer, stored)
		done()
		if err != nil {
			return err
		}
		if next.Session.ExpiresAt <= stored.Session.ExpiresAt {
			// At the renewal limit: the stream ends with this login.
			return nil
		}
		if err = each(next.Session); err != nil {
			return err
		}
		stored = next
	}
}

// loginAgain logs stored's account in again with its wallet key and the
// same session key, so the new session is a renewal (access.RenewalOf) of
// the old one and open streams move to it.
func (c Client) loginAgain(ctx context.Context, peer sfcp.Peer, stored Stored) (access.Session, error) {
	if c.Credentials == nil {
		return access.Session{}, ErrPrivateState
	}
	// The wallet key may be gone, or the account may have turned it off:
	// say which key failed and what to do.
	failed := func(err error) error {
		return fmt.Errorf("could not log in again with wallet key %q; run sfcli login again: %w", stored.LoginKey, err)
	}
	key, err := c.Credentials.PrivateKey(stored.LoginKey)
	if err != nil {
		return access.Session{}, failed(err)
	}
	defer clear(key)
	next, err := c.Login(ctx, peer, stored.Username, key)
	if err != nil {
		return access.Session{}, failed(err)
	}
	if !access.RenewalOf(next, stored.Session) {
		return access.Session{}, failed(sfcp.ErrAdmission)
	}
	return next, nil
}
