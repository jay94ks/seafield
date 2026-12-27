// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/firewall"
)

// AdoptClusterFirewallAction registers the cluster firewall of an export of an
// older cluster. Its payload is exportbundle.Adoption.
const AdoptClusterFirewallAction = "adopt-cluster-firewall"

// FirewallRuleAdoption is one operator rule of the item: the rule's ID is not
// carried (the new cluster numbers its own).
type FirewallRuleAdoption struct {
	Action   string
	Proto    string
	Ports    string   `json:",omitempty"`
	From     []string `json:",omitempty"`
	Comment  string   `json:",omitempty"`
	Required bool     `json:",omitempty"`
}

// FirewallAdoption is the Data of a "cluster-firewall" item: the cluster's
// policy and operator rules.
type FirewallAdoption struct {
	Policy string
	Rules  []FirewallRuleAdoption `json:",omitempty"`
}

// ClusterFirewallAdopted is the provenance the checkpoint of an adopted
// cluster firewall carries.
type ClusterFirewallAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	// Written is the SHA-256 of the firewall state the adoption stored.
	Written [32]byte
	// TakenBack: a later import took the adoption back (the firewall is the
	// default again). It is no longer listed, and the next item is a first
	// adoption.
	TakenBack bool `json:",omitempty"`
}

func (d FirewallAdoption) rules() []firewall.Rule {
	out := make([]firewall.Rule, 0, len(d.Rules))
	for _, r := range d.Rules {
		out = append(out, firewall.Rule{Action: r.Action, Proto: r.Proto, Ports: r.Ports, From: slices.Clone(r.From), Comment: r.Comment, Required: r.Required})
	}
	return out
}

func firewallWritten(f firewall.State) [32]byte {
	if f.Rules == nil {
		f.Rules = []firewall.Rule{}
	}
	raw, _ := json.Marshal(f)
	return sha256.Sum256(raw)
}

// clusterFirewallOrigin is the verifier's rule for who wrote a checkpoint: an
// ordinary change carries no provenance, and an adopt command's origin is
// valid only for the checkpoint that bears the provenance its payload makes,
// both ways (an item has Data exactly when it is not a takeback).
func clusterFirewallOrigin(change Change, adopted *ClusterFirewallAdopted, f firewall.State) bool {
	switch change.Action {
	case ClusterFirewallAction:
		return adopted == nil
	case AdoptClusterFirewallAction:
		var a exportbundle.Adoption
		if adopted == nil || canonical(change.Payload, &a) != nil || change.Expected != 0 || a.Kind != "cluster-firewall" || a.OldID != "cluster" || adopted.OldID != "cluster" || a.OldID != adopted.OldID || exportbundle.AdoptionDigest(a) != a.Digest {
			return false
		}
		if adopted.Written != firewallWritten(f) {
			return false
		}
		if adopted.TakenBack {
			return len(a.Data) == 0 && a.Replaces == adopted.ExportDigest
		}
		return len(a.Data) != 0 && a.Digest == adopted.ExportDigest && a.OldRevision == adopted.OldRevision
	}
	return false
}

// clusterFirewallDelta is what a change did, for the event: an ordinary
// change's own delta, and for an adopt command the delta its item stands for.
func clusterFirewallDelta(change Change) firewall.Delta {
	var d firewall.Delta
	if change.Action != AdoptClusterFirewallAction {
		_ = canonical(change.Payload, &d)
		return d
	}
	var a exportbundle.Adoption
	var item FirewallAdoption
	if canonical(change.Payload, &a) != nil {
		return d
	}
	if len(a.Data) == 0 {
		return firewall.Delta{Policy: firewall.PolicyReturn}
	}
	if !strictAdoptData(a.Data, &item) {
		return d
	}
	return firewall.Delta{Add: item.rules(), Policy: item.Policy}
}

// adoptClusterFirewall is the adopt-cluster-firewall reduction. The item
// replaces the whole firewall through the ordinary State.Change (delete every
// rule, add the item's, set its policy), so rule validation, the rule limit on
// the result and the numbering are the ordinary ones. A first adoption takes
// only a firewall nobody changed (revision 0) or one whose checkpoint has an
// adoption (a taken-back one too); anything else was changed in this cluster.
// The same content again, and an item equal to the default on an untouched
// firewall, write nothing (ADOPT_ALREADY); an empty Data takes the adoption
// back by returning to the default firewall.
func (p Policy) adoptClusterFirewall(s state.State, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "cluster-firewall")
	if code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	if a.OldID != "cluster" {
		return refuse(AdoptDigestMismatch, "adopt cluster-firewall: the item is not the cluster firewall")
	}
	current, _, adopted, err := p.clusterFirewallRecord(s)
	if err != nil {
		return nil, state.Invalid
	}
	removal := len(a.Data) == 0
	desired := FirewallAdoption{Policy: firewall.PolicyReturn}
	if !removal {
		desired = FirewallAdoption{}
		if !strictAdoptData(a.Data, &desired) || desired.Policy != firewall.PolicyReturn && desired.Policy != firewall.PolicyDrop {
			return refuse(AdoptDigestMismatch, "adopt cluster-firewall: the item's data is not a cluster firewall")
		}
	}
	var rec *adoptedSetting
	switch {
	case adopted != nil && !adopted.TakenBack:
		rec = &adoptedSetting{ExportDigest: adopted.ExportDigest, OldRevision: adopted.OldRevision}
	case adopted == nil && current.Revision != 0:
		// An ordinary change wrote the firewall after (or instead of) the
		// adoption: it carries no provenance, which is a change.
		rec = &adoptedSetting{ExportDigest: a.Replaces, Changed: true}
	}
	if verdict, w, vcode := adoptSettingCheck(a, rec, "the cluster firewall"); verdict == settingRefused {
		return w, vcode
	}
	rules := desired.rules()
	if current.Equivalent(desired.Policy, rules) {
		return refuse(AdoptAlready, "adopt cluster-firewall: the cluster firewall already has this content")
	}
	delta := firewall.Delta{Add: rules, Policy: desired.Policy}
	for _, r := range current.Rules {
		delta.Delete = append(delta.Delete, r.ID)
	}
	next, added, err := current.Change(current.Revision, delta)
	if err != nil {
		p.note("the cluster firewall adoption is refused: " + err.Error())
		return refuse(AdoptCheckRefused, "adopt cluster-firewall: the item does not fit this cluster (a rule is not valid, or there are too many)")
	}
	provenance := ClusterFirewallAdopted{ExportDigest: a.Digest, OldID: "cluster", OldRevision: a.OldRevision, Written: firewallWritten(next)}
	if removal {
		provenance.ExportDigest, provenance.OldRevision, provenance.TakenBack = adopted.ExportDigest, adopted.OldRevision, true
	}
	raw, err := json.Marshal(clusterFirewallCheckpoint{Schema: 1, Cluster: p.Cluster, Firewall: next, Last: ClusterFirewallChange{Origin: op, From: current.Revision, To: next.Revision, Added: added}, Adopted: &provenance})
	if err != nil || len(raw) > 1<<20 {
		return refuse(AdoptCheckRefused, "adopt cluster-firewall: the item does not fit this cluster (a rule is not valid, or there are too many)")
	}
	return writeCheckpoint(s, ClusterFirewallKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

// AdoptedClusterFirewall lists the cluster firewall when an export made it.
func (p Policy) AdoptedClusterFirewall(s state.State) (map[string]AdoptedItem, error) {
	_, _, adopted, err := p.clusterFirewallRecord(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	if adopted != nil && !adopted.TakenBack {
		out["cluster"] = AdoptedItem{Digest: adopted.ExportDigest, NewID: "cluster"}
	}
	return out, nil
}
