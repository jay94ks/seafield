// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// cdSubject is what a CD route names: an app (/t/{t}/apps/{app}/cd…) or a
// kept standalone (/t/{t}/standalone/{name}/cd…). A standalone runs as a
// progressive app inside sfcd (devel/design/progressive-app.md); its CD is
// the app CD on the standalone's internal scope, which the CD actions take
// as the App. The scope never shows in replies or errors: the screens know
// only the standalone's name.
type cdSubject struct {
	tenant, name string
	standalone   bool
}

func cdSubjectOf(r *http.Request) cdSubject {
	if name := r.PathValue("name"); name != "" {
		return cdSubject{tenant: r.PathValue("t"), name: name, standalone: true}
	}
	return cdSubject{tenant: r.PathValue("t"), name: r.PathValue("app")}
}

// key is the reply field that names the subject ("app" or "standalone").
func (s cdSubject) key() string {
	if s.standalone {
		return "standalone"
	}
	return "app"
}

// target is the web op Target, the history tab's prefix.
func (s cdSubject) target() string { return s.key() + "/" + s.name }

// cd is the subject's CD view and the App the CD actions sign; 404 not-cd
// without CD.
func (s cdSubject) cd(ctx context.Context, c sfc.Conn) (*sfc.AppCD, string, error) {
	if !s.standalone {
		_, cd, err := cdRow(ctx, c, s.tenant, s.name)
		return cd, s.name, err
	}
	v, err := c.Standalone(ctx, s.tenant, s.name)
	if err != nil {
		return nil, "", err
	}
	if v.CD == nil || v.Scope == "" {
		return nil, "", &httpErr{http.StatusNotFound, "not-cd", "no such kept standalone with automatic deployment"}
	}
	return v.CD, v.Scope, nil
}

// scope is the App the CD reads take: the app's name, or the standalone's
// internal scope (404 not-cd without CD).
func (s cdSubject) scope(ctx context.Context, c sfc.Conn) (string, error) {
	if !s.standalone {
		return s.name, nil
	}
	_, scope, err := s.cd(ctx, c)
	return scope, err
}
