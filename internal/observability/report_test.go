// SPDX-License-Identifier: Apache-2.0

package observability

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/access"
	"strings"
	"testing"
)

func TestNodeObservationSignatureAndOneSourceRemainMeasurementsOnly(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{61}, 32))
	r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 2, At: 1000, Host: &Host{Version: "1", CPUCapacity: 2e9, ModuleReady: true}}
	r.Signature = ed25519.Sign(key, SigningBytes(r))
	raw, _ := json.Marshal(r)
	decoded, err := Decode(raw)
	if err != nil || decoded.Source() != "host" {
		t.Fatal("signed observation", err)
	}
	for _, change := range []func(*Report){
		func(r *Report) { r.Node = "other-node" },
		func(r *Report) { r.At++ },
		func(r *Report) {
			r.Host.CPUCapacity = 1
			value := uint64(2)
			r.Host.CPUUsed = &value
			r.Signature = ed25519.Sign(key, SigningBytes(*r))
		},
		func(r *Report) {
			r.Usage = &Usage{Tenant: "tenant", Complete: true}
			r.Signature = ed25519.Sign(key, SigningBytes(*r))
		},
	} {
		copy, err := Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		change(&copy)
		if copy.Valid() {
			t.Fatal("mutated/mixed source observation accepted")
		}
	}
	if Fresh(1001+access.ClockSkewDefaultSeconds*1000, 1000) || !Fresh(1001, 1000) || Fresh(0, 1000) || Fresh(1000, 1000+MaxAge+1) || !Fresh(1000, 1000+MaxAge) {
		t.Fatal("future/missing/stale observation promoted")
	}
}

func TestHostClusterAppsAreBoundedFixedValues(t *testing.T) {
	ok := ClusterApp{Name: "web", Control: "node-config", Image: "sfc/web", Version: "0.9.0", Ports: []ClusterAppPort{{Name: "web", Port: 8080, Protocol: "tcp"}}, Digest: "sha256:" + strings.Repeat("a", 64), State: "running", Address: "10.254.1.2"}
	if !ok.valid() {
		t.Fatal("valid row refused")
	}
	// another control policy or the unknown state keeps the report valid
	other := ok
	other.Control, other.State, other.Reason = "api", "unknown", "status-unavailable"
	if !other.valid() {
		t.Fatal("another control policy refused")
	}
	for name, bad := range map[string]ClusterApp{
		"state":   {Name: "web", Control: "node-config", State: "weird"},
		"control": {Name: "web", Control: "Bad Policy", State: "running"},
		"address": {Name: "web", Control: "node-config", State: "running", Address: "10.254.1.2/24"},
		"reason":  {Name: "web", Control: "node-config", State: "failed", Reason: "line\nbreak"},
		"name":    {Name: "Web", Control: "node-config", State: "running"},
		"port":    {Name: "web", Control: "node-config", State: "running", Ports: []ClusterAppPort{{Name: "web", Port: 0, Protocol: "tcp"}}},
		"version": {Name: "web", Control: "node-config", State: "running", Version: "0.9 beta"},
	} {
		if bad.valid() {
			t.Fatal(name)
		}
	}
}

// Via names a third member carrying a live link; a direct link leaves it empty.
func TestLinkViaNamesAThirdMemberOnALiveLink(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{62}, 32))
	sign := func(via, dialer string) Report {
		r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 2, At: 2000, Link: &Link{ID: "node-a/node-b", Peer: "node-b", State: "up", Measurement: "quic-connection-cumulative", LastHandshakeAt: 1000, LastChangeAt: 1900, Dialer: dialer, Via: via}}
		r.Signature = ed25519.Sign(key, SigningBytes(r))
		return r
	}
	for _, c := range []struct {
		via, dialer string
		ok          bool
	}{{"", "node-a", true}, {"", "", true}, {"node-v", "node-a", true}, {"node-v", "", false}, {"node-a", "node-a", false}, {"node-b", "node-a", false}, {"Bad ID", "node-a", false}} {
		r := sign(c.via, c.dialer)
		raw, _ := json.Marshal(r)
		if _, err := Decode(raw); (err == nil) != c.ok {
			t.Fatalf("via=%q dialer=%q: err=%v, want ok=%t", c.via, c.dialer, err, c.ok)
		}
		if c.via == "" && bytes.Contains(raw, []byte(`"Via"`)) {
			t.Fatal("direct link serialized an empty Via")
		}
	}
}

func TestForwardBlocksAreFixedCodesAndKernelNames(t *testing.T) {
	if !(ForwardBlock{Code: "DOCKER_LEFTOVER", Family: "ip", Table: "nat", Chain: "DOCKER"}).valid() {
		t.Fatal("valid row refused")
	}
	for name, bad := range map[string]ForwardBlock{
		"code":   {Code: "OTHER", Family: "ip", Table: "filter", Chain: "FORWARD"},
		"family": {Code: "FORWARD_POLICY_DROP", Family: "arp", Table: "filter", Chain: "FORWARD"},
		"table":  {Code: "FORWARD_POLICY_DROP", Family: "ip", Table: "a b", Chain: "FORWARD"},
		"chain":  {Code: "FORWARD_POLICY_DROP", Family: "ip", Table: "filter", Chain: ""},
	} {
		if bad.valid() {
			t.Fatal(name)
		}
	}
}

// ShutdownAt marks a planned stop: only on a link that is down, and not later
// than the report.
func TestLinkShutdownMarkNeedsADownLinkAndAPastTime(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{62}, 32))
	sign := func(state string, shutdownAt uint64) Report {
		r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 2, At: 2000, Link: &Link{ID: "node-a/node-b", Peer: "node-b", State: state, Measurement: "quic-connection-cumulative", LastHandshakeAt: 1000, LastChangeAt: 1900, ShutdownAt: shutdownAt}}
		r.Signature = ed25519.Sign(key, SigningBytes(r))
		return r
	}
	for _, c := range []struct {
		state      string
		shutdownAt uint64
		ok         bool
	}{{"down", 1890, true}, {"down", 0, true}, {"up", 0, true}, {"up", 1890, false}, {"degraded", 1890, false}, {"down", 2001, false}} {
		raw, _ := json.Marshal(sign(c.state, c.shutdownAt))
		if _, err := Decode(raw); (err == nil) != c.ok {
			t.Fatalf("state=%s shutdownAt=%d: err=%v, want ok=%t", c.state, c.shutdownAt, err, c.ok)
		}
	}
}

// A newer node may send a transit line this build does not know: the report
// stays valid. A line that is long or not printable is still refused.
func TestHostTransitLineKeepsTheReportValidForUnknownSentences(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{62}, 32))
	valid := func(line string) bool {
		r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 2, At: 1000, Host: &Host{Version: "1", CPUCapacity: 2e9, ModuleReady: true, Transit: line}}
		r.Signature = ed25519.Sign(key, SigningBytes(r))
		return r.Valid()
	}
	for _, line := range []string{"", TransitOff, TransitOn, "transit on: a sentence from a newer node"} {
		if !valid(line) {
			t.Fatalf("%q refused", line)
		}
	}
	for _, line := range []string{strings.Repeat("x", 65), "two\nlines", "bell\x07"} {
		if valid(line) {
			t.Fatalf("%q accepted", line)
		}
	}
}

// An archive wait is a tenant, an archive id and one of the fixed codes; error
// text or a free-form reason makes the report invalid.
func TestArchiveWaitsAreFixedCodes(t *testing.T) {
	if !(ArchiveWait{Tenant: "t1", ID: "a-1", Code: "ARCHIVE_KEY_MISSING"}).valid() {
		t.Fatal("valid row refused")
	}
	for name, bad := range map[string]ArchiveWait{
		"code":   {Tenant: "t1", ID: "a-1", Code: "no key: sealed to another"},
		"empty":  {Tenant: "t1", ID: "a-1"},
		"tenant": {Tenant: "T 1", ID: "a-1", Code: "ARCHIVE_KEY_MISSING"},
		"id":     {Tenant: "t1", ID: "", Code: "ARCHIVE_KEY_MISSING"},
	} {
		if bad.valid() {
			t.Fatal(name)
		}
	}
}
