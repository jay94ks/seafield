// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/schema"
	"slices"
	"strings"
)

// ManagedNativeID is shared by original native admission and its owner. Dynamic
// backend observations do not mint a second listener identity.
//
// A spec with ServiceSet leaves its service list out of the identity, so a
// service can join or leave without a new native. One that Continues an
// earlier native keeps that native's ID: the listener was admitted when the
// list was still part of it.
func ManagedNativeID(key string, generation uint64, spec Spec) string {
	if spec.Continues != "" {
		return spec.Continues
	}
	spec.Lifecycle = schema.Lifecycle{}
	if spec.DynamicBackends {
		spec.BindingRevision = 0
		spec.Services = slices.Clone(spec.Services)
		for at := range spec.Services {
			spec.Services[at].Backends = nil
		}
	}
	if spec.ServiceSet {
		spec.Services = nil
	}
	raw, _ := json.Marshal(spec)
	h := sha256.Sum256(append([]byte(fmt.Sprintf("sfc-app-ingress-1\x00%s\x00%d\x00", key, generation)), raw...))
	return fmt.Sprintf("ingress/%x", h)
}

func validNativeID(id string) bool {
	rest, ok := strings.CutPrefix(id, "ingress/")
	if !ok || len(rest) != 64 {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}
