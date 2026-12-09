// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"net/http"

	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/web/store"
)

// My firewall presets (docs/reference/web-api/66-firewall-presets.md): the
// logged-in account's own named rule bundles, kept in the web's bbolt. They
// never reach sfcd by themselves; applying one is an ordinary
// POST /firewall or POST /nodes/{node}/firewall with the rules as add.

type firewallPresetView struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Rules     []firewallRuleView `json:"rules"`
	UpdatedAt string             `json:"updatedAt"`
	Revision  uint64             `json:"revision"`
}

type firewallPresetsView struct {
	Revision   uint64               `json:"revision"`
	Presets    []firewallPresetView `json:"presets"`
	MaxPresets int                  `json:"maxPresets"`
	MaxRules   int                  `json:"maxRules"`
	Added      []string             `json:"added,omitempty"`
}

func newFirewallPresetsView(p *store.FirewallPresets) firewallPresetsView {
	out := firewallPresetsView{Revision: p.Revision, Presets: []firewallPresetView{}, MaxPresets: store.MaxFirewallPresets, MaxRules: firewall.MaxRules}
	for _, x := range p.Presets {
		out.Presets = append(out.Presets, firewallPresetView{ID: x.ID, Name: x.Name, Rules: firewallRuleViews(x.Rules.Rules), UpdatedAt: rfc3339(x.UpdatedAt), Revision: x.Revision})
	}
	return out
}

// GET /me/firewall-presets: the caller's presets.
func (s *Server) handleFirewallPresets(w http.ResponseWriter, r *http.Request, ws *webSession) {
	p, err := s.opt.Store.FirewallPresets(ws.user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, newFirewallPresetsView(p))
}

type firewallPresetUpdateReq struct {
	ID     string             `json:"id"`
	Name   string             `json:"name,omitempty"`
	Add    []firewallRuleView `json:"add,omitempty"`
	Update []firewallRuleView `json:"update,omitempty"`
	Delete []string           `json:"delete,omitempty"`
}

// POST /me/firewall-presets {revision, add?:[{name, rules}],
// update?:[{id, name?, add?, update?, delete?}], delete?:[id]}: one delta
// at the presets' revision; 409 stale when they moved on.
func (s *Server) handleFirewallPresetsChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Revision uint64 `json:"revision"`
		Add      []struct {
			Name  string             `json:"name"`
			Rules []firewallRuleView `json:"rules"`
		} `json:"add,omitempty"`
		Update []firewallPresetUpdateReq `json:"update,omitempty"`
		Delete []string                  `json:"delete,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var d store.FirewallPresetDelta
	d.Delete = req.Delete
	for _, a := range req.Add {
		add := store.FirewallPresetAdd{Name: a.Name}
		for _, v := range a.Rules {
			add.Rules = append(add.Rules, v.rule())
		}
		d.Add = append(d.Add, add)
	}
	for _, u := range req.Update {
		up := store.FirewallPresetUpdate{ID: u.ID, Name: u.Name, Rules: firewall.Delta{Delete: u.Delete}}
		for _, v := range u.Add {
			up.Rules.Add = append(up.Rules.Add, v.rule())
		}
		for _, v := range u.Update {
			up.Rules.Update = append(up.Rules.Update, v.rule())
		}
		d.Update = append(d.Update, up)
	}
	p, added, err := s.opt.Store.ChangeFirewallPresets(ws.user.ID, req.Revision, d, s.now())
	switch {
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "stale", "the presets changed; reload them")
		return
	case errors.Is(err, store.ErrPreset):
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := newFirewallPresetsView(p)
	out.Added = added
	writeJSON(w, http.StatusOK, out)
}
