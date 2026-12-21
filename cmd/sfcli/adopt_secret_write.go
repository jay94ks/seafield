// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// adoptSecretWrite gives an adopted secret object its value: the ordinary
// write steps (prepare, dispatch, execute, observe, publish) with the sealed
// box in place of values, so the client never holds a plaintext and the
// voter opens the box with the cluster's import key. The write ID is fixed
// by the secret, so running it again continues the same write. Keys are the
// ones the export carries for the secret.
func (g *globals) adoptSecretWrite(c *cli.Context, s *session, realm, object, id string, keys []string, a *userauth.SecretAdopt) error {
	if a == nil || id == "" {
		return errors.New("adopt secret: no sealed value or write ID")
	}
	q := control.VaultWritePlanRequest{Realm: realm, ID: id, Object: object, Kind: secrets.ValueWrite, Keys: keys}
	intent, err := userauth.LoadSecretWrite(s.Home, s.Client, s.Stored.Session, realm, id)
	switch {
	case err == nil:
		if intent.Request.Object != object {
			return fmt.Errorf("write %s is already used by another secret", id)
		}
		return g.finishSecretWrite(c, s, intent, true, nil, a)
	case !errors.Is(err, userauth.ErrOperationMissing):
		return err
	}
	ctx, cancel := g.Deadline(c)
	plan, err := s.Client.PlanVaultWrite(ctx, s.Target, s.Stored.Session, q)
	if err == nil && plan.Write != nil && plan.Request.Object != object {
		err = fmt.Errorf("write %s already exists on the server for %s", id, plan.Request.Object)
	}
	var window api.WhoamiReply
	if err == nil {
		window, err = s.Client.Whoami(ctx, s.Target, s.Stored.Session)
	}
	cancel()
	if err != nil {
		return err
	}
	// A write that exists on the server without a local record is followed;
	// the sealed box is safe to send again (the voter opens the same item).
	if intent, err = userauth.StageSecretWrite(s.Home, s.Client, s.Stored.Session, plan, max(1, window.ModuleEpoch), plan.Write != nil); err != nil {
		return err
	}
	return g.finishSecretWrite(c, s, intent, plan.Write != nil, nil, a)
}
