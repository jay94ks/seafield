// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// openRegistryPush builds the pusher of one `sfcli image push`: this server
// writes to the registry's owner directly (its known address, the
// certificate the owner serves), logged in as the pushing user's session
// with a grant that userauth checks again before every blob and manifest.
func (r *Runtime) openRegistryPush(ctx context.Context, session access.Session, target userauth.RegistryPushTarget, login func(context.Context) (api.RegistryCredential, error)) (userauth.RegistryPusher, error) {
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	book, err := r.controlPolicy.Registries(view.State)
	if err != nil {
		return nil, err
	}
	entry, ok := book.Entry(target.Tenant, target.Registry)
	if !ok || entry.Deleted {
		return nil, sfcp.ErrAdmission
	}
	spec := entry.Spec
	// The registry's token endpoint takes the account's login name, not its ID.
	catalog, err := r.controlPolicy.Catalog(view.State)
	if err != nil {
		return nil, err
	}
	username, ok := registryLoginName(catalog, session)
	if !ok {
		return nil, sfcp.ErrAdmission
	}
	renew := func() ([]byte, error) {
		credential, err := login(ctx)
		if err != nil {
			return nil, err
		}
		return credential.Credential, nil
	}
	client, err := registryclient.NewRenewingAt(spec.Authority, r.managedRegistryAddress(ctx, spec), []byte(username), r.managedRegistryCertificates(ctx, spec), renew)
	if err != nil {
		return nil, err
	}
	return &registryPusher{client: client, repository: target.Repository, login: login}, nil
}

// registryLoginName is the name a session's account logs in to a registry
// with, the one registryAuthorization compares.
func registryLoginName(c access.Catalog, session access.Session) (string, bool) {
	user, ok := c.User(session.User)
	return user.Username, ok && user.Username != ""
}

type registryPusher struct {
	client     *registryclient.Access
	repository string
	login      func(context.Context) (api.RegistryCredential, error)
}

// refresh re-checks the user's right to push before bytes move.
func (p *registryPusher) refresh(ctx context.Context) error {
	credential, err := p.login(ctx)
	clear(credential.Credential)
	return err
}

func (p *registryPusher) Have(ctx context.Context, digest string) (int64, bool, error) {
	if err := p.refresh(ctx); err != nil {
		return 0, false, err
	}
	return p.client.HaveBlob(ctx, p.repository, digest)
}

func (p *registryPusher) PutBlob(ctx context.Context, digest string, size int64, body io.Reader) error {
	if err := p.refresh(ctx); err != nil {
		return err
	}
	return p.client.PutBlob(ctx, p.repository, digest, size, body)
}

func (p *registryPusher) OpenUpload(ctx context.Context, id string, size int64) (string, int64, error) {
	if err := p.refresh(ctx); err != nil {
		return "", 0, err
	}
	return p.client.OpenUpload(ctx, p.repository, id, size)
}

func (p *registryPusher) FinishUpload(ctx context.Context, id, digest string, offset, size int64, body io.Reader) error {
	if err := p.refresh(ctx); err != nil {
		return err
	}
	return p.client.FinishUpload(ctx, p.repository, id, digest, offset, size, body)
}

func (p *registryPusher) PutManifest(ctx context.Context, ref, mediaType string, body []byte) (string, error) {
	if err := p.refresh(ctx); err != nil {
		return "", err
	}
	return p.client.PutManifest(ctx, p.repository, ref, mediaType, body)
}

func (p *registryPusher) Close() error {
	p.client.Close()
	return nil
}
