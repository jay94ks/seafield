// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/registry"
)

// ExternalRegistry is one live definition of an external image registry and
// the revision of its entry.
type ExternalRegistry struct {
	Spec     images.Source
	Revision uint64
}

// RegistryData is the Data of a "registries" item. Type says which kind of
// registry it is; only "external" can be exported by this build. A credential
// or CA is a reference to a secret (realm, id, key names), never a value: the
// secrets are adopted before the registries that name them.
type RegistryData struct {
	Type   string
	Source images.Source
}

// ExternalRegistries converts the external registry definitions. OldID is
// "external/<tenant>/<id>" (an empty tenant is the cluster's own registry).
func ExternalRegistries(all []ExternalRegistry) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, r := range all {
		raw, err := json.Marshal(RegistryData{Type: "external", Source: r.Spec})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: "external/" + r.Spec.Tenant + "/" + r.Spec.ID, OldRevision: max(r.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// HostedRegistry is one live hosted registry definition and the revision of
// its entry.
type HostedRegistry struct {
	Spec     registry.Specification
	Revision uint64
}

// HostedData is the Data of a hosted "registries" item: the definition only.
// The run, its owner's observations and its budget reservation are live state
// the new cluster makes again; the blob store is the native volume the
// definition names, which the volumes kind adopts in place first.
type HostedData struct {
	Type string
	Spec registry.Specification
}

// HostedRegistries converts the hosted registry definitions. OldID is
// "hosted/<tenant>/<id>". volumes holds the OldID of every exported volume; a
// registry whose volume is not among them is refused by name, because adopting
// it would find no blob store.
func HostedRegistries(all []HostedRegistry, volumes map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, r := range all {
		if key := r.Spec.Volume.Key(); !volumes[key] {
			return nil, fmt.Errorf("the hosted registry %s/%s keeps its blobs in the volume %s, which is not exported", r.Spec.Tenant, r.Spec.ID, key)
		}
		raw, err := json.Marshal(HostedData{Type: "hosted", Spec: r.Spec})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: "hosted/" + r.Spec.Tenant + "/" + r.Spec.ID, OldRevision: max(r.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
