// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestRegistrySpecificationSeparatesListenAuthorityCertificateAndVolumeOwner(t *testing.T) {
	cluster := [32]byte{1}
	s := Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: "node-a", Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: volumes.Scope{Cluster: cluster, Tenant: "tenant", Registry: "private", ID: "data", Generation: 1}, Enabled: true, Metadata: MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 1, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
	if err := s.Validate(cluster); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Specification){
		"foreign-volume":          func(s *Specification) { s.Volume.Tenant = "other" },
		"fake-app":                func(s *Specification) { s.Volume.App = "pretend" },
		"foreign-registry":        func(s *Specification) { s.Volume.Registry = "other" },
		"credential-in-authority": func(s *Specification) { s.Authority = "user@registry.example.test:5443" },
		"port-zero":               func(s *Specification) { s.Authority = "registry.example.test:0" },
		"authority-path":          func(s *Specification) { s.Authority = "registry.example.test:5443/tenant" },
		"schema":                  func(s *Specification) { s.Schema = 2 },
		"unbounded-requests":      func(s *Specification) { s.MaxRequests = 0 },
		"long-token":              func(s *Specification) { s.TokenSeconds = 301 },
	} {
		t.Run(name, func(t *testing.T) {
			next := s
			mutate(&next)
			if next.Validate(cluster) == nil {
				t.Fatal("invalid management scope accepted")
			}
		})
	}
	fixed := s
	fixed.Volume.Registry = ""
	if err := fixed.Validate(cluster); err != nil {
		t.Fatal("pre-registered fixed reference shape", err)
	}
	mapped := s
	mapped.Authority = "registry.example.test" // ingress gateway's 443, owner listens on 5443
	if err := mapped.Validate(cluster); err != nil {
		t.Fatal("authority port different from the listen port", err)
	}
	changed := s
	changed.Authority = "other.example.test:5443"
	if changed.Digest() == s.Digest() {
		t.Fatal("authority not bound to spec")
	}
}

// A server id may start with a digit, and a refusal names the wrong field.
func TestRegistrySpecificationServerIDAndRefusedField(t *testing.T) {
	cluster := [32]byte{1}
	s := Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: "96625ba449bf6094", Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: volumes.Scope{Cluster: cluster, Tenant: "tenant", Registry: "private", ID: "data", Generation: 1}, Metadata: MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 1, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
	if err := s.Validate(cluster); err != nil {
		t.Fatal(err)
	}
	s.Node = "96625"
	if err := s.Validate(cluster); !errors.Is(err, ErrStorage) || !strings.Contains(err.Error(), "invalid node") {
		t.Fatal(err)
	}
}
