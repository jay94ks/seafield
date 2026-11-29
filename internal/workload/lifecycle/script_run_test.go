// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/storage"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func scriptPolicyInput(root []byte) (TenantPolicy, SourceDescriptor) {
	p := sourcePolicy()
	return p, SourceDescriptor{Tenant: p.Tenant, SDK: contract.Schema, Digest: sha256.Sum256(root), Length: uint64(len(root))}
}

func scriptStore(t *testing.T, seed byte) (*SourceStore, [32]byte) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "sources.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	request := probeRequest()
	clusterBytes, _ := hex.DecodeString(request.Cluster)
	var cluster [32]byte
	copy(cluster[:], clusterBytes)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32))
	t.Cleanup(func() { clear(key) })
	store, err := OpenSources(db, cluster, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, cluster
}

// Real SourceStore DB and real QuickJS; the TCP/authority adapters here inject
// observations. Docker, node scheduling and control are not simulated.
func TestStoredScriptRunsAndRetainsUnknownAfterAuthorityChange(t *testing.T) {
	root := []byte(`export default async function check(req, probe) {
  const r = await probe.connect({ service: "web", port: 80, send: "PING", readBytes: 2 });
  if (!r.connected || String.fromCharCode(...r.data) !== "OK") return { status: "fail", reason: "dead" };
  return { status: "pass" };
}
`)
	for _, scenario := range []string{"accepted", "denied", "revoked-after-check", "bounded-local", "bounded-revoked", "bounded-local-denied"} {
		t.Run(scenario, func(t *testing.T) {
			policy, descriptor := scriptPolicyInput(root)
			policy.Execution.Capabilities = append([]string{"connect"}, policy.Execution.Capabilities...)
			request := probeRequest()
			content := descriptor.ContentDigest()
			request.SourceDigest = hex.EncodeToString(content[:])
			request.RunID = hashText("stored-script/" + scenario)
			request.DeadlineUnixMilli = time.Now().Add(5 * time.Second).UnixMilli()
			store, _ := scriptStore(t, 143)
			if _, err := store.Stage(context.Background(), descriptor, root, policy); err != nil {
				t.Fatal(err)
			}
			checks, permits, localCalls := 0, 0, 0
			denied := errors.New("current Task denied")
			authorize := func(context.Context) error {
				permits++
				if scenario == "denied" || scenario == "revoked-after-check" && permits == 3 || scenario == "bounded-revoked" && permits == 2 {
					return denied
				}
				return nil
			}
			probe := &probeFixture{connect: func(_ context.Context, q contract.TCPProbe) (contract.TCPResult, error) {
				checks++
				if q.Service != "web" || q.Port != 80 || string(q.Request) != "PING" || q.ReadBytes != 2 {
					t.Error("probe arguments changed", q)
				}
				return contract.TCPResult{Connected: true, Data: []byte("OK")}, nil
			}}
			var before []func(context.Context) error
			if strings.HasPrefix(scenario, "bounded-") {
				before = append(before, func(context.Context) error {
					localCalls++
					if scenario == "bounded-local-denied" {
						return denied
					}
					return nil
				})
			}
			result, err := store.RunScript(context.Background(), descriptor, policy, request, probe, authorize, nil, before...)
			if scenario == "accepted" || scenario == "bounded-local" {
				wantPermits, wantLocal := 3, 0
				if scenario == "bounded-local" {
					wantPermits, wantLocal = 2, 1
				}
				if err != nil || result.Status != contract.Pass || checks != 1 || permits != wantPermits || localCalls != wantLocal {
					t.Fatal(result, err, checks, permits)
				}
			} else if !errors.Is(err, denied) || result.Status != contract.Unknown || scenario == "denied" && checks != 0 || scenario == "revoked-after-check" && checks != 1 || scenario == "bounded-revoked" && (checks != 1 || permits != 2 || localCalls != 1) || scenario == "bounded-local-denied" && (checks != 0 || permits != 1 || localCalls != 1) {
				t.Fatal("lost authority changed execution facts", result, err, checks, permits)
			}
		})
	}
}

func TestStoredScriptRefusesCapabilityAndForeignDigest(t *testing.T) {
	root := []byte(`export default async function check(req, probe) { await probe.connect({ service: "web", port: 80 }); return { status: "pass" }; }`)
	policy, descriptor := scriptPolicyInput(root)
	store, _ := scriptStore(t, 151)
	if _, err := store.Stage(context.Background(), descriptor, root, policy); err != nil {
		t.Fatal(err)
	}
	request := probeRequest()
	content := descriptor.ContentDigest()
	request.SourceDigest = hex.EncodeToString(content[:])
	request.DeadlineUnixMilli = time.Now().Add(5 * time.Second).UnixMilli()
	calls := 0
	probe := &probeFixture{connect: func(context.Context, contract.TCPProbe) (contract.TCPResult, error) {
		calls++
		return contract.TCPResult{Connected: true}, nil
	}}
	allow := func(context.Context) error { return nil }
	// The policy grants no connect capability: the guard refuses the call
	// and the script's unhandled rejection is Unknown, never Pass.
	result, err := store.RunScript(context.Background(), descriptor, policy, request, probe, allow, nil)
	if err == nil || result.Status != contract.Unknown || calls != 0 {
		t.Fatal("capability guard bypassed", result, err, calls)
	}
	foreign := request
	foreign.SourceDigest = hashText("other")
	if result, err = store.RunScript(context.Background(), descriptor, policy, foreign, probe, allow, nil); err == nil || result.Status != contract.Unknown {
		t.Fatal("foreign source digest ran", result, err)
	}
}
